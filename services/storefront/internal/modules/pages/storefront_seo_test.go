package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func headTags(t *testing.T, result Result) map[string][]string {
	t.Helper()
	head, _, ok := strings.Cut(string(result.HTML), "</head>")
	if !ok {
		t.Fatalf("missing head, status %d", result.Status)
	}
	tags := map[string][]string{}
	z := html.NewTokenizer(strings.NewReader(head))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return tags
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		token := z.Token()
		attrs := map[string]string{}
		for _, a := range token.Attr {
			attrs[a.Key] = a.Val
		}
		var k, v string
		switch token.Data {
		case "link":
			k, v = attrs["rel"], attrs["href"]
			if k == "alternate" {
				k = attrs["hreflang"]
			}
		case "meta":
			k, v = attrs["name"]+attrs["property"], attrs["content"]
		case "title":
			if z.Next() == html.TextToken {
				k, v = "title", string(z.Text())
			}
		default:
			continue
		}
		tags[k] = append(tags[k], v)
	}
}

func TestLocalizedSEOResponses(t *testing.T) {
	s := newShopPages(t)
	tee := s.Product("Tee", "tee", "10")
	s.Exec(`WITH f AS (INSERT INTO commerce.media_files(url,alt_text,width,height,mime_type) VALUES('/media/tee.jpg','A tee',1200,600,'image/jpeg') RETURNING id)
 INSERT INTO commerce.product_media SELECT $1,id,1 FROM f`, tee)
	s.Exec(`UPDATE commerce.products SET description='<p>Soft &amp; warm</p>',seo_title='English Tee' WHERE id=$1`, tee)
	collection := s.ID64(`INSERT INTO commerce.collections(title,slug,mode,storefront_visible) VALUES ('Summer','summer','manual',true) RETURNING id`)
	page := s.ID64(`INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES ('page','About','about','publish') RETURNING id`)
	blog := s.ID64(`INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES ('blog','News','news','publish') RETURNING id`)
	article := s.ID64(`INSERT INTO commerce.content_entries(kind,blog_id,title,slug,status,body_html) VALUES ('article',$1,'Hello','hello','publish','<p>Article</p>') RETURNING id`, blog)
	translate := func(kind string, id int64, field, value string) {
		s.Exec(`INSERT INTO commerce.translation_fields VALUES($1,$2,$3,'','fr_FR',$4,$5,repeat('a',64),gen_random_uuid())`, s.ID, kind, id, field, value)
	}
	translate("product", tee, "slug", "maillot")
	translate("product", tee, "title", "Maillot")
	translate("merqa_collection", collection, "slug", "ete")
	translate("page", page, "slug", "equipe")
	translate("post", blog, "slug", "journal")
	translate("post", article, "slug", "bonjour")
	const origin = "https://shop.test"
	for _, pair := range [][2]string{
		{"/products/tee", "/fr/products/maillot"},
		{"/collections/summer", "/fr/collections/ete"},
		{"/pages/about", "/fr/pages/equipe"},
		{"/blogs/news", "/fr/blogs/journal"},
		{"/blogs/news/hello", "/fr/blogs/journal/bonjour"},
	} {
		for _, path := range pair {
			result := s.page(t, path+"?utm_source=test")
			if result.Status != 200 {
				t.Errorf("%s status %d", path, result.Status)
				continue
			}
			tags := headTags(t, result)
			want := map[string]string{"canonical": origin + path, "og:url": origin + path, "en-US": origin + pair[0], "x-default": origin + pair[0], "fr-FR": origin + pair[1]}
			if path == "/fr/products/maillot" {
				want["og:title"] = "Maillot"
				want["description"] = "Soft & warm"
				want["og:image"] = origin + "/media/tee.jpg"
				want["twitter:image"] = want["og:image"]
				want["twitter:title"] = "Maillot"
				want["og:locale"] = "fr_FR"
				if strings.Count(string(result.HTML), `"@type":"Product"`) != 1 {
					t.Error("expected one Product schema")
				}
			}
			if path == "/fr/blogs/journal/bonjour" {
				want["og:type"] = "article"
				want["description"] = "Article"
			}
			for k, v := range want {
				if got := tags[k]; len(got) != 1 || got[0] != v {
					t.Errorf("%s %s = %v, want %s", path, k, got, v)
				}
			}
		}
	}
	s.Exec(`INSERT INTO commerce.products(title,slug,status,online_store,product_kind,regular_price)
 SELECT 'Tee','item-'||n,'active',true,'simple',10 FROM generate_series(1,25) n`)
	paginated := headTags(t, s.page(t, "/collections/all?page=2&sort_by=price-ascending"))
	if strings.Join(paginated["canonical"], ",") != origin+"/collections/all?page=2" || len(paginated["en-US"])+len(paginated["fr-FR"])+len(paginated["x-default"]) != 0 {
		t.Errorf("unexpected pagination metadata %v", paginated)
	}
	translate("product", tee, "seo_title", "Maillot français")
	translate("product", tee, "seo_description", "Description française")
	translated := headTags(t, s.page(t, "/fr/products/maillot"))
	if strings.Join(translated["description"], ",") != "Description française" || strings.Join(translated["og:title"], ",") != "Maillot français" {
		t.Errorf("translated overrides %v", translated)
	}
	missing := s.page(t, "/products/missing")
	tags := headTags(t, missing)
	if missing.Status != 404 || strings.Join(tags["robots"], ",") != "noindex" || len(tags["canonical"])+len(tags["og:url"])+len(tags["en-US"]) != 0 {
		t.Errorf("missing product status=%d canonical=%v", missing.Status, tags["canonical"])
	}
}

func TestStorefrontStructuredData(t *testing.T) {
	s := newShopPages(t)
	const title = "Tee & </script> <b>sale</b>"
	s.Product(title, "tee", "10")
	blog := s.ID64(`INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES ('blog','News','news','publish') RETURNING id`)
	s.Exec(`INSERT INTO commerce.content_entries(kind,blog_id,title,slug,status,body_html) VALUES ('article',$1,$2,'hello','publish','<p>Article</p>')`, blog, title)
	for _, tc := range []struct {
		path  string
		types []string
	}{
		{"/", []string{"WebSite", "Organization"}},
		{"/fr/products/tee", []string{"Product", "BreadcrumbList"}},
		{"/collections/all", []string{"BreadcrumbList"}},
		{"/blogs/news/hello", []string{"BlogPosting"}},
	} {
		res := s.page(t, tc.path)
		found := map[string]int{}
		for _, part := range strings.Split(string(res.HTML), `<script type="application/ld+json">`)[1:] {
			raw, _, _ := strings.Cut(part, "</script>")
			var node struct {
				Type  string `json:"@type"`
				Graph []struct {
					Type string `json:"@type"`
				} `json:"@graph"`
				Headline        string
				ItemListElement []struct {
					Item     string
					Position int
				}
				Offers struct {
					PriceCurrency string
					Price         string
				}
			}
			if err := json.Unmarshal([]byte(raw), &node); err != nil {
				t.Fatalf("%s invalid JSON-LD: %v %.500s", tc.path, err, raw)
			}
			found[node.Type]++
			for _, n := range node.Graph {
				found[n.Type]++
			}
			switch node.Type {
			case "BlogPosting":
				if node.Headline != title {
					t.Errorf("headline %q", node.Headline)
				}
			case "Product":
				if node.Offers.PriceCurrency != "EUR" || node.Offers.Price != "5.00" {
					t.Errorf("offer %+v", node.Offers)
				}
			case "BreadcrumbList":
				n := len(node.ItemListElement)
				if n < 2 || node.ItemListElement[n-1].Item != "https://shop.test"+tc.path {
					t.Errorf("trail %v", node.ItemListElement)
				}
				for i, v := range node.ItemListElement {
					if v.Position != i+1 || !strings.HasPrefix(v.Item, "https://shop.test/") {
						t.Errorf("bad crumb %+v", v)
					}
				}
			}
		}
		for _, kind := range tc.types {
			if found[kind] != 1 {
				t.Errorf("%s %s count %d", tc.path, kind, found[kind])
			}
		}
	}
}
