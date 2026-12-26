package commerceread

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func TestWorkspaceTranslationsRenderWithMarketFallback(t *testing.T) {
	db := pgtest.Pool(t)
	f := nativefixture.New(t, db)
	f.Exec("INSERT INTO store_markets(markets) VALUES ($1::jsonb)", strings.Replace(twoMarkets, `["fr_FR"]`, `["fr_FR","de_DE"]`, 1))
	pid := f.Variable("Mug", "mug", "Size", "Small", "Large")
	vid := f.Variant(pid, "Small", "8.00", "publish")
	media := f.ID64(`INSERT INTO commerce.media_files(name,url,mime_type,alt_text) VALUES ('Front','/front.png','image/png','Original alt') RETURNING id`)
	f.Exec(`INSERT INTO commerce.product_media VALUES($1,$2,1)`, pid, media)
	f.Exec(`UPDATE commerce.product_variants SET title=NULL,image_id=$2 WHERE id=$1`, vid, media)
	main := f.ID64(`INSERT INTO commerce.menus(handle,title,items) VALUES ('main','Main','[{"id":1,"key":"sale","kind":"custom","title":"Sale","url":"/sale/"}]') RETURNING id`)
	f.Exec(`INSERT INTO commerce.menus(handle,title,items) VALUES ('footer','Footer','[{"id":1,"key":"sale","kind":"custom","title":"Different","url":"/other/"}]')`)
	blog := f.ID64(`INSERT INTO commerce.content_entries(kind,status,title,slug) VALUES('blog','publish','Journal','journal') RETURNING id`)
	article := f.ID64(`INSERT INTO commerce.content_entries(kind,status,title,slug,blog_id,excerpt,body_html) VALUES('article','publish','Summer','summer',$1,'Excerpt','<p>Body</p>') RETURNING id`, blog)
	menuItem := f.ID64(`SELECT commerce.translation_child_id($1,'id:1')`, main)
	term := f.ID64(`SELECT v.id FROM commerce.product_option_values v JOIN commerce.product_options o ON o.id=v.option_id WHERE o.product_id=$1 AND v.name='Small'`, pid)
	insert := func(kind string, id int64, locale, field, value string) {
		f.Exec(`INSERT INTO commerce.translation_fields VALUES($1,$2,$3,'',$4,$5,$6,repeat('a',64),gen_random_uuid())`, f.ID, kind, id, locale, field, value)
	}
	ctx := data.Context{Market: "fr", Locale: "de_DE"}
	reader := Reader{DB: db}
	for _, step := range []struct{ locale, menu, option, alt, post string }{
		{"", "Sale", "Small", "Original alt", "Summer"},
		{"", "Sale", "Small", "Edited alt", "Summer"},
		{"en_US", "Primary menu", "Primary small", "Primary alt", "Primary summer"},
		{"fr_FR", "Menu FR", "Petit", "Image FR", "Été"},
		{"de_DE", "Menü", "Klein", "Bild", "Sommer"},
	} {
		t.Run(fmt.Sprintf("locale_%s", step.locale), func(t *testing.T) {
			if step.alt == "Edited alt" {
				f.Exec(`UPDATE commerce.media_files SET alt_text=$2 WHERE id=$1`, media, step.alt)
			}
			if step.locale != "" {
				insert("menu_item", menuItem, step.locale, "title", step.menu)
				insert("product_option_value", term, step.locale, "name", step.option)
				insert("image", media, step.locale, "alt", step.alt)
				insert("post", article, step.locale, "title", step.post)
			}
			page, err := reader.Page(t.Context(), f.ID, ctx, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "mug"}, Refs: []data.Ref{{Kind: "menu", ID: "main"}, {Kind: "menu", ID: "footer"}, {Kind: "image", ID: strconv.FormatInt(media, 10)}}})
			if err != nil {
				t.Fatal(err)
			}
			p := page.Product
			if p == nil || p.Options[0].Values[0] != step.option || p.Variants[0].Options[0] != step.option || p.Variants[0].Title != step.option {
				t.Fatalf("option and variant: %+v", p)
			}
			if page.Resources.Images[0].Alt != step.alt || p.Images[0].Alt != step.alt || p.Variants[0].Image == nil || p.Variants[0].Image.Alt != step.alt {
				t.Fatalf("want %q for theme, product and variant images, got %+v / %+v / %+v", step.alt, page.Resources.Images, p.Images, p.Variants[0].Image)
			}
			if menus := page.Resources.Menus; len(menus) != 2 || menus[0].Items[0].Title != step.menu || menus[1].Items[0].Title != "Different" {
				t.Fatalf("menus: %+v", menus)
			}
			post, err := reader.Page(t.Context(), f.ID, ctx, data.PageDataRequest{Route: data.Route{Kind: "page", Path: "blogs/journal/summer"}})
			if err != nil || post.Article == nil || post.Article.Title != step.post || post.Article.ContentHTML != "<p>Body</p>" {
				t.Fatalf("article: %+v %v", post, err)
			}
		})
	}
	// A translated article slug occupies the nested route only.
	insert("post", article, "de_DE", "slug", "journal")
	blogPage, err := reader.Page(t.Context(), f.ID, ctx, data.PageDataRequest{Route: data.Route{Kind: "page", Path: "blogs/journal"}})
	if err != nil || blogPage.Blog == nil || blogPage.Blog.Articles[0].Slug != "journal" {
		t.Fatalf("blog route shadowed: %+v %v", blogPage, err)
	}
	articlePage, err := reader.Page(t.Context(), f.ID, ctx, data.PageDataRequest{Route: data.Route{Kind: "page", Path: "blogs/journal/journal"}})
	if err != nil || articlePage.Article == nil || articlePage.Article.Title != "Sommer" {
		t.Fatalf("translated article slug: %+v %v", articlePage, err)
	}
}
