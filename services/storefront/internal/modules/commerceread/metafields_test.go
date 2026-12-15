package commerceread

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/customgraph"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
	themerefs "tabcommerce.io/themeproto/refs"
	themevalues "tabcommerce.io/themeproto/values"
)

// countingDB counts the statements of a page read that touch custom field documents.
type countingDB struct {
	*pgxpool.Pool
	documents *atomic.Int64
}

func (c countingDB) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	tx, err := c.Pool.BeginTx(ctx, opts)
	return countingTx{tx, c.documents}, err
}

type countingTx struct {
	pgx.Tx
	documents *atomic.Int64
}

func (c countingTx) count(sql string) {
	if strings.Contains(sql, "native_metafield_documents") {
		c.documents.Add(1)
	}
}

func (c countingTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.count(sql)
	return c.Tx.Query(ctx, sql, args...)
}

func (c countingTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	c.count(sql)
	return c.Tx.QueryRow(ctx, sql, args...)
}

func (c countingTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.count(sql)
	return c.Tx.Exec(ctx, sql, args...)
}

func TestStorefrontPagesShowOnlyPublicProductAndVariantFields(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Exec(`INSERT INTO store_markets(markets) VALUES ($1::jsonb)`, twoMarkets)

	tee := s.Product("Tee", "tee", "20.00")
	partner := s.Product("Socks", "socks", "5.00")
	draft := s.Product("Draft", "draft", "9.00")
	s.Exec(`UPDATE commerce.products SET status = 'draft' WHERE id = $1`, draft)
	mug := s.Variable("Mug", "mug", "Size", "S", "L", "XL")
	small := s.Variant(mug, "S", "8.00", "publish")
	large := s.Variant(mug, "L", "9.00", "publish")
	hidden := s.Variant(mug, "XL", "1.00", "private")
	about := s.ID64(`INSERT INTO commerce.content_entries(kind, title, slug, status) VALUES ('page', 'Care guide', 'care', 'publish') RETURNING id`)
	secret := s.ID64(`INSERT INTO commerce.content_entries(kind, title, slug, status) VALUES ('page', 'Secret', 'secret', 'draft') RETURNING id`)
	blog := s.ID64(`INSERT INTO commerce.content_entries(kind, title, slug, status) VALUES ('blog', 'News', 'news', 'publish') RETURNING id`)
	story := s.ID64(`INSERT INTO commerce.content_entries(kind, blog_id, title, slug, status) VALUES ('article', $1, 'Made in Porto', 'porto', 'publish') RETURNING id`, blog)
	collection := s.ID64(`INSERT INTO commerce.collections(title, slug, mode, storefront_visible) VALUES ('All', 'all-things', 'manual', true) RETURNING id`)
	s.Exec(`INSERT INTO commerce.collection_products(collection_id, product_id, position, manual) VALUES ($1, $2, 1, true), ($1, $3, 2, true), ($1, $4, 3, true)`, collection, tee, mug, partner)

	s.Exec(`INSERT INTO commerce.native_field_definitions(owner_type, namespace, key, name, value_type, is_list, public_read) VALUES
	  ('product', 'custom', 'material', 'Material', 'single_line_text_field', false, true),
	  ('product', 'custom', 'features', 'Features', 'single_line_text_field', true, true),
	  ('product', 'custom', 'weight_g', 'Weight', 'number_integer', false, true),
	  ('product', 'custom', 'ratio', 'Ratio', 'number_decimal', false, true),
	  ('product', 'custom', 'is_new', 'New', 'boolean', false, true),
	  ('product', 'custom', 'release', 'Release', 'date', false, true),
	  ('product', 'custom', 'pairs_with', 'Pairs with', 'product_reference', true, true),
	  ('product', 'custom', 'best_size', 'Best size', 'variant_reference', false, true),
	  ('product', 'custom', 'care_page', 'Care', 'page_reference', false, true),
	  ('product', 'custom', 'secret_page', 'Secret', 'page_reference', false, true),
	  ('product', 'custom', 'story', 'Story', 'article_reference', false, true),
	  ('product', 'internal', 'cost_note', 'Cost note', 'single_line_text_field', false, false),
	  ('variant', 'custom', 'fit', 'Fit', 'single_line_text_field', false, true),
	  ('variant', 'internal', 'bin', 'Bin', 'single_line_text_field', false, false),
	  ('customer', 'custom', 'nickname', 'Nickname', 'single_line_text_field', false, true)`)
	ref := func(kind string, id int64) string {
		return `{"kind":"` + kind + `","id":"` + strconv.FormatInt(id, 10) + `"}`
	}
	s.Exec(`INSERT INTO commerce.native_metafield_documents(source_id, owner_type, owner_id, values_json) VALUES
	  ($1, 'product', $2, jsonb_build_object('custom', jsonb_build_object(
	      'material', 'cotton', 'features', jsonb_build_array('organic', 'heavy'), 'weight_g', '180', 'ratio', '0.75',
	      'is_new', true, 'release', '2026-03-01',
	      'pairs_with', jsonb_build_array($3::jsonb, $4::jsonb, $5::jsonb),
	      'best_size', $6::jsonb, 'care_page', $7::jsonb, 'secret_page', $8::jsonb, 'story', $9::jsonb,
	      'undefined_key', 'never shown'),
	    'internal', jsonb_build_object('cost_note', 'margin 60%'))),
	  ($1, 'variant', $10, '{"custom":{"fit":"slim"},"internal":{"bin":"A-7"}}'),
	  ($1, 'variant', $11, '{"custom":{"fit":"loose"}}'),
	  ($1, 'product', $12, '{"custom":{"material":"stoneware"}}'),
	  ($1, 'product', $13, '{"custom":{"material":"wool"}}')`,
		s.ID, tee, ref("product", partner), ref("product", draft), ref("product", mug),
		ref("variant", large), ref("page", about), ref("page", secret), ref("article", story),
		small, hidden, mug, partner)
	s.Exec(`UPDATE commerce.native_field_definitions SET position=1 WHERE key IN ('care_page','secret_page')`)
	customer := s.Customer("ann@example.com")
	s.Exec(`INSERT INTO commerce.native_metafield_documents(source_id, owner_type, owner_id, values_json) VALUES ($1, 'customer', $2, '{"custom":{"nickname":"Ann"}}')`, s.ID, customer)

	s.Exec(`WITH token AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256('demo'),'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id),
 app AS (INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'app_demo','{products.read}',id,sha256('family'),sha256('refresh') FROM token RETURNING id)
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id)
 SELECT 'product','app_demo','note','PrivateNote','single_line_text_field',false,id FROM app;
`)
	s.Exec(`UPDATE commerce.native_metafield_documents SET values_json=values_json||'{"app_demo":{"note":"private"}}' WHERE owner_type='product' AND owner_id=$1`, tee)
	documents := &atomic.Int64{}
	reader := Reader{DB: countingDB{db, documents}}
	us := data.Context{Market: "us", Locale: "en_US"}

	page := render(t, reader, s, us, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "tee"}, RequestPath: "/products/tee"}, nil)
	fields := page.Product.Metafields
	if fields["app_demo"] != nil {
		t.Fatal("app namespace leaked")
	}
	if len(page.Product.Specifications) != 1 || page.Product.Specifications[0].Key != "custom.care_page" || drop(page.Product.Specifications[0].Value)["url"] != "/pages/care" {
		t.Fatal(page.Product.Specifications)
	}
	if _, leaked := fields["internal"]; leaked {
		t.Fatalf("a private definition reached the storefront: %+v", fields)
	}
	if _, leaked := field(fields, "custom", "undefined_key"); leaked {
		t.Fatalf("a value without a definition reached the storefront: %+v", fields)
	}
	for key, want := range map[string]any{"material": "cotton", "weight_g": int64(180), "ratio": 0.75, "is_new": true, "release": "2026-03-01"} {
		if got, _ := field(fields, "custom", key); got["value"] != want || got["is_list"] != false {
			t.Fatalf("%s: got %#v, want %#v", key, got, want)
		}
	}
	if f, _ := field(fields, "custom", "features"); f["is_list"] != true || !reflect.DeepEqual(f["value"], []any{"organic", "heavy"}) {
		t.Fatalf("a text list keeps its items in order: %#v", f)
	}
	pairs, _ := field(fields, "custom", "pairs_with")
	list, _ := pairs["value"].([]any)
	if len(list) != 2 || drop(list[0])["title"] != "Socks" || drop(list[0])["url"] != "/products/socks" || drop(list[1])["title"] != "Mug" {
		t.Fatalf("a product list keeps its visible targets in order and drops the draft: %#v", pairs)
	}
	if drop(list[0])["metafields"] != nil {
		t.Fatalf("a referenced product carries no fields of its own (one hop): %#v", list[0])
	}
	best, _ := field(fields, "custom", "best_size")
	if v := drop(best["value"]); v["id"] != strconv.FormatInt(large, 10) || v["title"] != "L" || drop(v["product"])["title"] != "Mug" || v["url"] != "/products/mug?variant="+strconv.FormatInt(large, 10) {
		t.Fatalf("a variant reference resolves to the variant and its product: %#v", best)
	}
	if care, _ := field(fields, "custom", "care_page"); drop(care["value"])["title"] != "Care guide" || drop(care["value"])["url"] != "/pages/care" {
		t.Fatalf("a page reference resolves to the published page: %#v", care)
	}
	if got, ok := field(fields, "custom", "secret_page"); !ok || got["value"] != nil {
		t.Fatalf("an unpublished page target is nil, not a fallback: %#v", got)
	}
	if story, _ := field(fields, "custom", "story"); drop(story["value"])["url"] != "/blogs/news/porto" {
		t.Fatalf("an article reference resolves under its blog: %#v", story)
	}

	// Variants carry their own public fields; a private variant never appears, nor do its fields.
	mugPage := render(t, reader, s, us, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "mug"}, RequestPath: "/products/mug"}, nil)
	for _, v := range mugPage.Product.Variants {
		switch v.ID {
		case strconv.FormatInt(small, 10):
			if f, _ := field(v.Metafields, "custom", "fit"); f["value"] != "slim" || v.Metafields["internal"] != nil {
				t.Fatalf("variant fields: %+v", v.Metafields)
			}
		case strconv.FormatInt(large, 10):
			if v.Metafields != nil {
				t.Fatalf("a variant without a document has no fields: %+v", v.Metafields)
			}
		default:
			t.Fatalf("unexpected variant %s (private %d)", v.ID, hidden)
		}
	}

	// A collection page reads every listed product's and variant's fields in one query.
	documents.Store(0)
	listing := render(t, reader, s, us, data.PageDataRequest{Route: data.Route{Kind: "collection", Path: "all-things"}, RequestPath: "/collections/all-things"}, nil)
	if n := documents.Load(); n != 1 {
		t.Fatalf("a collection page of %d products read custom field documents %d times", len(listing.Collection.Products), n)
	}
	materials := map[string]any{}
	for _, p := range listing.Collection.Products {
		f, _ := field(p.Metafields, "custom", "material")
		materials[p.Title] = f["value"]
	}
	if materials["Tee"] != "cotton" || materials["Mug"] != "stoneware" || materials["Socks"] != "wool" || len(materials) != 3 {
		t.Fatalf("listed products carry their fields: %+v", materials)
	}

	// The public product query (Storefront API JSON) does not carry custom fields.
	result, err := reader.Query(ctx, s.ID, us, data.ProductQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range result.Products {
		if p.Metafields != nil {
			t.Fatalf("product query leaked custom fields: %+v", p.Metafields)
		}
	}

	// Closing a definition hides its values on the next read.
	s.Exec(`UPDATE commerce.native_field_definitions SET public_read = false WHERE owner_type = 'product' AND key = 'material'`)
	page = render(t, reader, s, us, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "tee"}, RequestPath: "/products/tee"}, nil)
	if _, shown := field(page.Product.Metafields, "custom", "material"); shown {
		t.Fatalf("a closed definition still shows: %+v", page.Product.Metafields)
	}
}

// render reads a page and projects its Custom Data as the Storefront does. The page also travels
// as JSON (as developer page data does to CLI preview) and must project to the same fields.
func render(t *testing.T, reader Reader, s nativefixture.Store, mc data.Context, in data.PageDataRequest, plan *themerefs.DataPlan) *data.PageData {
	t.Helper()
	in.DataPlan = plan
	page, err := reader.Page(t.Context(), s.ID, mc, in)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	var remote data.PageData
	if err := json.Unmarshal(raw, &remote); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*data.PageData{page, &remote} {
		if err := storefront.ApplyCustomData(p, plan); err != nil {
			t.Fatal(err)
		}
	}
	local, _ := json.Marshal(projected(page))
	travelled, _ := json.Marshal(projected(&remote))
	if string(local) != string(travelled) {
		t.Fatalf("custom data projects differently after JSON:\nlocal  %s\nremote %s", local, travelled)
	}
	return page
}

// projected is everything Liquid reads of a page's Custom Data.
func projected(page *data.PageData) map[string]any {
	out := map[string]any{"bindings": page.CustomBindings}
	customgraph.EachProduct(page, func(p *data.Product) {
		out["product:"+p.ID] = p.Metafields
		for _, v := range p.Variants {
			out["variant:"+v.ID] = v.Metafields
		}
	})
	return out
}

func field(m data.Metafields, ns, key string) (themevalues.Metafield, bool) {
	group, _ := m[ns].(map[string]any)
	f, ok := group[key].(themevalues.Metafield)
	return f, ok
}

func drop(v any) map[string]any {
	switch m := v.(type) {
	case map[string]any:
		return m
	case themevalues.Metafield:
		return m
	case themevalues.Bindings:
		return m
	}
	return nil
}

// A theme's declared Custom Data (dynamic sources, template selections) resolves on the store's own
// database: metaobject pages and entries, and reference paths through product fields, with only public
// fields and visible targets.
func TestStorefrontPagesResolveDeclaredCustomData(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Exec(`INSERT INTO store_markets(markets) VALUES ($1::jsonb)`, twoMarkets)
	us := data.Context{Market: "us", Locale: "en_US"}
	reader := Reader{DB: db}

	s.Exec(`INSERT INTO commerce.metaobject_definitions(id,type,name,storefront_access) VALUES(1,'guide','Guide','public_read'),(2,'part','Part','public_read'),(3,'secret','Secret','none')`)
	s.Exec(`INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,is_list,public) VALUES
	  (1,1,'copy','Copy','single_line_text_field',false,true),(2,1,'memo','Memo','single_line_text_field',false,false),
	  (3,1,'parts','Parts','mixed_reference',true,true),(4,2,'label','Label','single_line_text_field',false,true)`)
	s.Exec(`INSERT INTO commerce.custom_reference_targets VALUES(3,2)`)
	s.Exec(`INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status,values_json) VALUES
	  (1,1,'fit-notes','active','{"copy":"Runs small","memo":"supplier note","parts":[{"kind":"metaobject","id":"3"},{"kind":"metaobject","id":"4"},{"kind":"metaobject","id":"2"}]}'),
	  (2,2,'collar','active','{"label":"Collar"}'),(3,2,'cuff','active','{"label":"Cuff"}'),(4,2,'draft','draft','{"label":"Draft"}'),
	  (5,3,'hidden','active','{}')`)
	s.Exec(`INSERT INTO commerce.custom_reference_edges VALUES(1,1,3,0,2,3),(1,1,3,1,2,4),(1,1,3,2,2,2)`)

	step := func(ns, key string) themerefs.DataStep { return themerefs.DataStep{Namespace: ns, Key: key} }
	sel := func(kind, id string, path ...themerefs.DataStep) themerefs.DataSelection {
		return themerefs.DataSelection{Root: themerefs.Ref{Kind: kind, ID: id}, Path: path}
	}
	parts := themerefs.DataStep{Key: "parts", First: 1}
	label := themerefs.DataStep{Key: "label", OnType: "part"}
	plan := &themerefs.DataPlan{Version: 1, Selections: []themerefs.DataSelection{
		sel("metaobject", "current", step("", "copy")), sel("metaobject", "current", parts, label),
		sel("metaobject", "1", step("", "memo")), sel("metaobject", "5", step("", "copy")), sel("product", "current", step("custom", "material")),
	}}
	page := render(t, reader, s, us, data.PageDataRequest{Route: data.Route{Kind: "metaobject", Path: "guide/fit-notes"}, RequestPath: "/pages/guide/fit-notes"}, plan)
	if page.Metaobject == nil || page.Metaobject.ID != "1" || page.Metaobject.URL != "/pages/guide/fit-notes" {
		t.Fatalf("object page: %+v", page.Metaobject)
	}
	entry := drop(page.CustomBindings["metaobject"])
	if copy := drop(entry["copy"]); copy["value"] != "Runs small" {
		t.Fatalf("metaobject:current copy: %#v", entry)
	}
	list, _ := drop(entry["parts"])["value"].([]any)
	if len(list) != 1 || drop(drop(list[0])["label"])["value"] != "Cuff" || drop(drop(entry["parts"])["page_info"])["has_next_page"] != true {
		t.Fatalf("a list window counts only visible targets, in stored order: %#v", entry["parts"])
	}
	resources := drop(page.CustomBindings[themerefs.ResourcesBinding])
	if fixed := drop(resources["metaobject:1"]); fixed == nil || fixed["memo"] != nil {
		t.Fatalf("a static root shows only public fields: %#v", fixed)
	}
	if hidden := drop(resources["metaobject:5"]); hidden != nil {
		t.Fatalf("an entry of a private definition resolved: %#v", hidden)
	}

	// Product paths follow references through product fields: pairs_with → its material.
	tee := s.Product("Tee", "tee", "20.00")
	socks := s.Product("Socks", "socks", "5.00")
	s.Exec(`INSERT INTO commerce.native_field_definitions(owner_type, namespace, key, name, value_type, is_list, public_read) VALUES
	  ('product', 'custom', 'pairs_with', 'Pairs with', 'product_reference', true, true),
	  ('product', 'custom', 'material', 'Material', 'single_line_text_field', false, true)`)
	s.Exec(`INSERT INTO commerce.native_metafield_documents(source_id, owner_type, owner_id, values_json) VALUES
	  ($1, 'product', $2, jsonb_build_object('custom', jsonb_build_object('pairs_with', jsonb_build_array(jsonb_build_object('kind', 'product', 'id', $4::text))))),
	  ($1, 'product', $3, '{"custom":{"material":"wool"}}')`, s.ID, tee, socks, strconv.FormatInt(socks, 10))
	hop := &themerefs.DataPlan{Version: 1, Selections: []themerefs.DataSelection{sel("product", "current", step("custom", "pairs_with"), step("custom", "material"))}}
	page = render(t, reader, s, us, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "tee"}, RequestPath: "/products/tee"}, hop)
	selected, _ := drop(drop(drop(page.CustomBindings["product"])["metafields"])["custom"])["pairs_with"].(themevalues.Metafield)
	targets, _ := selected["value"].([]any)
	if len(targets) != 1 || drop(targets[0])["title"] != "Socks" {
		t.Fatalf("pairs_with: %#v", selected)
	}
	material, _ := drop(drop(drop(targets[0])["metafields"])["custom"])["material"].(themevalues.Metafield)
	if material["value"] != "wool" {
		t.Fatalf("a declared second hop reads the target's own field: %#v", targets[0])
	}
	// The open field without the hop still renders, one hop deep.
	if f, _ := field(page.Product.Metafields, "custom", "pairs_with"); len(f["value"].([]any)) != 1 {
		t.Fatalf("open field: %#v", f)
	}

	// Cursors are not offered: a plan asking for one fails rather than shows a wrong window.
	after := &themerefs.DataPlan{Version: 1, Selections: []themerefs.DataSelection{sel("metaobject", "current", themerefs.DataStep{Key: "parts", After: "x"})}}
	_, err := reader.Page(t.Context(), s.ID, us, data.PageDataRequest{Route: data.Route{Kind: "metaobject", Path: "guide/fit-notes"}, DataPlan: after})
	if !errors.Is(err, customgraph.ErrInvalid) {
		t.Fatalf("after cursor: %v", err)
	}
}
