package imports

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Persist both the REST collection and its page. Variations are paged per
// parent. No server-supplied Link or next URL is ever followed with credentials.
type wooCursor struct {
	Part, Page, ParentPage int
	Parents                []int64
	LastParents            bool
	Last                   int64
	First                  int64
}

func (m sourceReader) getWoo(ctx context.Context, target string, authenticated bool, limit int64) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, nil, sourceFailure(SourceInvalid)
	}
	if authenticated {
		if m.woo.Base != m.base || !strings.HasPrefix(target, m.base+"/wp-json/wc/v3/") {
			return nil, nil, sourceFailure(SourceURLInvalid)
		}
		req.SetBasicAuth(m.woo.Key, m.woo.Secret)
	}
	client := *m.http
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return nil, nil, sourceFailure(transportClass(err))
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, nil, sourceFailure(statusClass(res.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, nil, sourceFailure(transportClass(err))
	}
	if int64(len(raw)) > limit {
		return nil, nil, sourceFailure(SourceInvalid)
	}
	return raw, res.Header, nil
}

func (m sourceReader) wooList(ctx context.Context, route string, q url.Values, page, size int) ([]json.RawMessage, bool, error) {
	q.Set("page", strconv.Itoa(page))
	q.Set("per_page", strconv.Itoa(size))
	raw, h, err := m.getWoo(ctx, m.base+"/wp-json/"+route+"?"+q.Encode(), strings.HasPrefix(route, "wc/v3/"), sourcePageBytes)
	if err != nil {
		return nil, false, err
	}
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil || rows == nil || len(rows) > size {
		return nil, false, sourceFailure(SourceInvalid)
	}
	done := len(rows) < size
	if total := h.Get("X-WP-TotalPages"); total != "" {
		n, err := strconv.Atoi(total)
		if err != nil || n < 0 || n > page && len(rows) == 0 || n == 0 && len(rows) > 0 {
			return nil, false, sourceFailure(SourceInvalid)
		}
		done = page >= n
	}
	for _, row := range rows {
		if _, ok := sourceID(row); !ok {
			return nil, false, sourceFailure(SourceInvalid)
		}
	}
	return rows, done, nil
}

var wooRoutes = map[string][]string{
	"terms":      {"wc/v3/products/categories", "wc/v3/products/tags", "wc/v3/products/brands"},
	"products":   {"wc/v3/products"},
	"variations": {"wc/v3/products"},
	"customers":  {"wc/v3/customers"},
	"orders":     {"wc/v3/orders"},
	"reviews":    {"wc/v3/products/reviews"},
	"content":    {"wp/v2/pages", "wp/v2/posts"},
	"media":      {"wp/v2/media"},
}

func wooPage(ctx context.Context, m sourceReader, r JobResource, size int) (sourcePage, error) {
	var out sourcePage
	c := wooCursor{Page: 1, ParentPage: 1}
	routes := wooRoutes[r.Resource]
	if r.After != "" && json.Unmarshal([]byte(r.After), &c) != nil || c.Part < 0 || c.Part >= len(routes) || c.Page < 1 || c.ParentPage < 1 || size < 1 || size > sourcePageSize {
		return out, sourceFailure(SourceInvalid)
	}
	route := routes[c.Part]
	q := url.Values{"order": {"asc"}, "orderby": {"id"}}
	var parent int64
	switch r.Resource {
	case "variations":
		if len(c.Parents) == 0 {
			rows, last, err := m.wooList(ctx, route, url.Values{"type": {"variable"}, "orderby": {"id"}, "order": {"asc"}, "_fields": {"id"}}, c.ParentPage, sourcePageSize)
			if err != nil {
				return out, err
			}
			lastID := r.Cursor
			for _, v := range rows {
				id, _ := sourceID(v)
				if id <= lastID {
					return out, sourceFailure(SourceInvalid)
				}
				c.Parents = append(c.Parents, id)
				lastID = id
			}
			if len(c.Parents) == 0 {
				return sourcePage{Done: true}, nil
			}
			c.LastParents = last
			c.ParentPage++
		}
		parent = c.Parents[0]
		route += "/" + strconv.FormatInt(parent, 10) + "/variations"
		q.Set("orderby", "menu_order")
	case "reviews":
		q.Set("status", "all")
	case "customers":
		q.Set("role", "customer")
	case "content":
		q.Set("status", "publish")
	case "terms":
		q.Set("hide_empty", "false")
	}
	rows, done, err := m.wooList(ctx, route, q, c.Page, size)
	var failure *SourceError
	if errors.As(err, &failure) && failure.Class == SourceReaderMissing && route == "wc/v3/products/brands" {
		done = true
		err = nil
	}
	if err != nil {
		return out, err
	}
	// Some caches ignore page parameters. Even when sorted by menu order,
	// a variation page must not replay the previous slice.
	if len(rows) > 0 {
		first, _ := sourceID(rows[0])
		if first == c.First {
			return out, sourceFailure(SourceInvalid)
		}
		c.First = first
	}
	var mapped []wooRow
	for _, raw := range rows {
		id, _ := sourceID(raw)
		if parent == 0 && id <= c.Last || id == c.Last {
			return out, sourceFailure(SourceInvalid)
		}
		c.Last = id
		item, err := m.wooItem(ctx, r.Resource, c.Part, parent, raw)
		if err != nil {
			return out, err
		}
		mapped = append(mapped, item)
	}
	if err := m.enrichWoo(ctx, r.Resource, mapped); err != nil {
		return out, err
	}
	for _, item := range mapped {
		b, err := json.Marshal(item)
		if err != nil {
			return out, sourceFailure(SourceInvalid)
		}
		out.Items = append(out.Items, b)
	}
	out.Cursor = c.Last
	if parent != 0 {
		out.Cursor = parent
	}
	c.Page++
	if done {
		c.Page = 1
		c.Last = 0
		c.First = 0
		if parent != 0 {
			c.Parents = c.Parents[1:]
			out.Done = len(c.Parents) == 0 && c.LastParents
		} else {
			c.Part++
			out.Done = c.Part == len(routes)
		}
	}
	if !out.Done {
		b, _ := json.Marshal(c)
		out.After = string(b)
	}
	return out, nil
}
