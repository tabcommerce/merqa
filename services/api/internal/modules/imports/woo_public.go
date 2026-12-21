package imports

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/sync/errgroup"
)

// Resolve public links only inside the source installation. Do not copy
// arbitrary query strings (preview tokens and password reset links).
func (m sourceReader) publicPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || u.Fragment != "" || strings.ContainsAny(u.Path, "\\\r\n") || strings.Contains(u.Path, "..") || strings.HasPrefix(u.Path, "//") {
		return ""
	}
	base, _ := url.Parse(m.base)
	if !strings.EqualFold(base.Host, u.Host) || base.Scheme != u.Scheme || !strings.HasPrefix(u.Path, base.Path+"/") {
		return ""
	}
	if u.RawQuery != "" {
		q := u.Query()
		if len(q) != 1 {
			return ""
		}
		for k := range q {
			if k != "p" && k != "page_id" && k != "product" && k != "product_cat" {
				return ""
			}
		}
		u.RawQuery = q.Encode()
	}
	return u.RequestURI()
}

func (m sourceReader) publicURL(p string) string {
	u, _ := url.Parse(m.base)
	return u.Scheme + "://" + u.Host + p
}

func headSEO(raw []byte) map[string]string {
	z := html.NewTokenizer(bytes.NewReader(raw))
	fields := map[string]string{}
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken && kind != html.EndTagToken {
			continue
		}
		t := z.Token()
		if t.Data == "body" || t.Data == "head" && kind == html.EndTagToken {
			break
		}
		if kind == html.EndTagToken {
			continue
		}
		a := map[string]string{}
		for _, v := range t.Attr {
			a[v.Key] = strings.TrimSpace(v.Val)
		}
		switch t.Data {
		case "title":
			if z.Next() == html.TextToken {
				fields["title"] = strings.TrimSpace(string(z.Text()))
			}
		case "meta":
			switch name := strings.ToLower(a["name"]); name {
			case "description", "robots":
				fields[name] = a["content"]
			}
			switch key := strings.ToLower(a["property"]); key {
			case "og:title", "og:description":
				fields[key] = a["content"]
			}
		case "link":
			switch strings.ToLower(a["rel"]) {
			case "canonical":
				fields["canonical"] = a["href"]
			case "alternate":
				if a["hreflang"] != "" {
					fields["hreflang"] = "present"
				}
			}
		}
	}
	for _, k := range []string{"title", "description"} {
		if fields[k] == "" {
			fields[k] = fields["og:"+k]
		}
	}
	return fields
}

// Keep network I/O out of page transactions. The Store API exposes category
// permalinks that wc/v3 omits. Never infer a path from a store's default slug.
func (m sourceReader) enrichWoo(ctx context.Context, resource string, rows []wooRow) error {
	var system map[int64]bool
	if resource == "content" && len(rows) > 0 && rows[0]["type"] == "page" {
		var err error
		system, err = m.wooSystemPages(ctx)
		if err != nil {
			return err
		}
	}
	var group errgroup.Group
	group.SetLimit(2)
	for _, row := range rows {
		if row["skip"] != nil {
			continue
		}
		if row["taxonomy"] == "product_cat" && row["path"] == "" {
			group.Go(func() error {
				id := row["id"].(int64)
				raw, _, err := m.getWoo(ctx, m.base+"/wp-json/wc/store/v1/products/categories/"+strconv.FormatInt(id, 10), false, 1<<20)
				if err != nil {
					return err
				}
				var cat struct {
					ID        int64
					Permalink string
				}
				if json.Unmarshal(raw, &cat) != nil || cat.ID != id || m.publicPath(cat.Permalink) == "" {
					return sourceFailure(SourceInvalid)
				}
				row["path"] = m.publicPath(cat.Permalink)
				return nil
			})
			continue
		}
		if resource != "products" && resource != "content" {
			continue
		}
		if system[row["id"].(int64)] {
			row["seo_review"], row["post_status"] = true, "draft"
			continue
		}
		p, _ := row["path"].(string)
		if p == "" {
			if resource == "content" || row["post_status"] == "publish" {
				row["missing_permalink"], row["post_status"] = true, "draft"
			}
			continue
		}
		group.Go(func() error {
			read, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			raw, headers, err := m.getWoo(read, m.publicURL(p), false, 2<<20)
			if err != nil {
				row["seo_unavailable"], row["post_status"] = true, "draft"
				return nil
			}
			fields := headSEO(raw)
			if bytes.Contains(raw, []byte("post-password-form")) {
				row["skip"] = "protected_content"
				delete(row, "path")
				return nil
			}
			if fields["title"] == "" && fields["description"] == "" {
				row["seo_unavailable"] = true
			}
			robots := strings.ToLower(fields["robots"] + "," + strings.Join(headers.Values("X-Robots-Tag"), ","))
			if strings.Contains(robots, "noindex") || strings.Contains(robots, "none") {
				row["noindex"], row["post_status"] = true, "draft"
			}
			if fields["canonical"] != "" && m.publicPath(fields["canonical"]) != p {
				row["custom_canonical"] = true
			}
			if fields["hreflang"] != "" {
				row["language_links"] = true
			}
			row["seo"] = map[string]string{"title": fields["title"], "description": fields["description"]}
			return nil
		})
	}
	return group.Wait()
}

// Limit inventory to a sample and a small number of index children. Store
// only relative source paths until preview reconciliation.
func (m sourceReader) sitemap(ctx context.Context) map[string]bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	paths := map[string]bool{}
	roots := []string{m.base + "/wp-sitemap.xml", m.base + "/sitemap_index.xml", m.base + "/sitemap.xml"}
	seen := map[string]bool{}
	// Spend the time budget on links in the discovered index. Only try
	// another convention if the previous tree yielded no usable paths.
	var queue []string
	for len(seen) < 10 && len(paths) < 2000 && ctx.Err() == nil {
		if len(queue) == 0 {
			if len(paths) > 0 || len(roots) == 0 {
				break
			}
			queue, roots = roots[:1:1], roots[1:]
		}
		target := queue[0]
		queue = queue[1:]
		if seen[target] {
			continue
		}
		seen[target] = true
		raw, _, err := m.getWoo(ctx, target, false, 4<<20)
		if err != nil {
			continue
		}
		var doc struct {
			URLs     []string `xml:"url>loc"`
			Children []string `xml:"sitemap>loc"`
		}
		if xml.Unmarshal(raw, &doc) != nil {
			continue
		}
		for _, loc := range doc.URLs {
			if p := m.publicPath(strings.TrimSpace(loc)); p != "" {
				paths[p] = true
			}
			if len(paths) >= 2000 {
				break
			}
		}
		for _, loc := range doc.Children {
			if p := m.publicPath(strings.TrimSpace(loc)); p != "" && strings.HasSuffix(p, ".xml") {
				queue = append(queue, m.publicURL(p))
			}
			if len(queue) >= 15 {
				break
			}
		}
	}
	return paths
}

// The source's cart, checkout, account and shop use dynamic blocks or
// shortcodes. Copying them verbatim as live pages would break checkout.
func (m sourceReader) wooSystemPages(ctx context.Context) (map[int64]bool, error) {
	ids := map[int64]bool{}
	for _, group := range []string{"advanced", "products"} {
		raw, _, err := m.getWoo(ctx, m.base+"/wp-json/wc/v3/settings/"+group+"?_fields=id,value", true, 1<<20)
		if err != nil {
			return nil, err
		}
		var settings []struct {
			ID    string
			Value json.RawMessage
		}
		if json.Unmarshal(raw, &settings) != nil {
			return nil, sourceFailure(SourceInvalid)
		}
		for _, setting := range settings {
			switch setting.ID {
			case "woocommerce_shop_page_id", "woocommerce_cart_page_id", "woocommerce_checkout_page_id", "woocommerce_myaccount_page_id":
				var value sourceText
				if json.Unmarshal(setting.Value, &value) != nil {
					return nil, sourceFailure(SourceInvalid)
				}
				if id, err := strconv.ParseInt(string(value), 10, 64); err == nil && id > 0 {
					ids[id] = true
				}
			}
		}
	}
	return ids, nil
}
