package commerceread

import (
	"slices"
	"strconv"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

const searchMarkets = `[
 {"id":"us","name":"United States","primary":true,"active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_US"]},
 {"id":"cn","name":"China","active":true,"countries":["CN"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["zh_CN"],"parent_id":"us",
  "inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"custom","shipping":"inherit"}},
 {"id":"de","name":"Germany","active":true,"countries":["DE"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["de_DE"],"parent_id":"us",
  "inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"custom","shipping":"inherit"}}]`

// A shopper searches in the language their market reads. The term matches as a substring, so a
// two-character Chinese word inside an unspaced title and the tail of a German compound both find the
// product; the store's own text and SKUs keep matching in every market.
func TestSearchMatchesTranslationsAndTheStoresOwnText(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Markets(searchMarkets)
	translate := func(id int64, market, locale, field, value string) {
		t.Helper()
		s.Exec(`INSERT INTO commerce.translation_fields(source_id, object_type, object_id, market_id, locale, field, value, source_digest, revision)
		        VALUES ($1, 'product', $2, $3, $4, $5, $6, repeat('a', 64), gen_random_uuid())`, s.ID, id, market, locale, field, value)
	}
	hoodie := s.Product("Classic Cotton Hoodie", "hoodie", "40")
	s.Exec(`UPDATE commerce.products SET short_description = '<p>Soft &amp; warm fleece</p>', sku = 'HD-100' WHERE id = $1`, hoodie)
	translate(hoodie, "", "zh_CN", "title", "经典纯棉连帽卫衣")
	translate(hoodie, "", "zh_CN", "short_description", "<p>手感柔软，经久耐用</p>")
	translate(hoodie, "", "de_DE", "title", "Klassischer Baumwollkapuzenpullover")
	translate(hoodie, "", "de_DE", "short_description", "Weicher Griff und lange Lebensdauer")
	wallet := s.Product("Leather Wallet", "wallet", "25")
	translate(wallet, "", "zh_CN", "title", "真皮钱包")
	translate(wallet, "", "de_DE", "title", "Ledergeldbörse")
	translate(wallet, "de", "", "title", "Portemonnaie aus Leder") // the German market's own wording
	mug := s.Variable("Mug", "mug", "Size", "S", "L")
	small := s.Variant(mug, "S", "8", "publish")
	hidden := s.Variant(mug, "L", "9", "private")
	s.Exec(`UPDATE commerce.product_variants SET sku = 'MUG-S-01' WHERE id = $1`, small)
	s.Exec(`UPDATE commerce.product_variants SET sku = 'MUG-L-99' WHERE id = $1`, hidden)
	draft := s.Product("Draft Hoodie", "draft-hoodie", "40")
	s.Exec(`UPDATE commerce.products SET status = 'draft' WHERE id = $1`, draft)
	translate(draft, "", "zh_CN", "title", "草稿卫衣")

	reader := Reader{DB: db}
	us, cn, de := data.Context{Market: "us", Locale: "en_US"}, data.Context{Market: "cn", Locale: "zh_CN"}, data.Context{Market: "de", Locale: "de_DE"}
	search := func(mc data.Context, term string) []int64 {
		t.Helper()
		res, err := reader.Query(t.Context(), s.ID, mc, data.ProductQuery{Search: term})
		if err != nil {
			t.Fatalf("search %q in %s: %v", term, mc.Market, err)
		}
		ids := make([]int64, len(res.Products))
		for i, p := range res.Products {
			ids[i], _ = strconv.ParseInt(p.ID, 10, 64)
		}
		slices.Sort(ids)
		if res.Total != len(ids) {
			t.Fatalf("search %q in %s: total %d, %d products", term, mc.Market, res.Total, len(ids))
		}
		return ids
	}
	for _, c := range []struct {
		name string
		in   data.Context
		term string
		want []int64
	}{
		{"a two-character Chinese word inside an unspaced title", cn, "卫衣", []int64{hoodie}},
		{"a Chinese word in the translated summary", cn, "柔软", []int64{hoodie}},
		{"one Chinese word shared by two titles", cn, "真皮", []int64{wallet}},
		{"the store's own title still matches in a translated market", cn, "hoodie", []int64{hoodie}},
		{"the tail of a German compound", de, "pullover", []int64{hoodie}},
		{"the middle of a German compound, any case", de, "KAPUZEN", []int64{hoodie}},
		{"a German umlaut word", de, "geldbörse", []int64{wallet}},
		{"the market's own wording", de, "portemonnaie", []int64{wallet}},
		{"another market's wording stays out", cn, "portemonnaie", nil},
		{"another language's translation stays out", us, "卫衣", nil},
		{"another language's translation stays out of a translated market", cn, "pullover", nil},
		{"the store's own summary, as plain text", us, "soft & warm", []int64{hoodie}},
		{"markup is not text", us, "<p>", nil},
		{"a product SKU", us, "hd-1", []int64{hoodie}},
		{"a published variant's SKU", cn, "MUG-S", []int64{mug}},
		{"a private variant's SKU stays out", us, "MUG-L", nil},
		{"SKUs do not run together", us, "01\nMUG", nil},
		{"a wildcard is a character, not a pattern", us, "%", nil},
		{"an underscore is a character, not a pattern", us, "h_odie", nil},
		{"blank padding is ignored", us, "  cotton   hoodie ", []int64{hoodie}},
		{"no match", de, "zzz", nil},
	} {
		if got := search(c.in, c.term); !slices.Equal(got, c.want) {
			t.Errorf("%s: search %q in %s found %v, want %v", c.name, c.term, c.in.Market, got, c.want)
		}
	}

	// The projection follows every write in the writer's transaction.
	s.Exec(`UPDATE commerce.translation_fields SET value = '经典纯棉连帽外套' WHERE object_id = $1 AND locale = 'zh_CN' AND field = 'title'`, hoodie)
	if got := search(cn, "卫衣"); len(got) != 0 {
		t.Errorf("the replaced Chinese title still matches: %v", got)
	}
	if got := search(cn, "外套"); !slices.Equal(got, []int64{hoodie}) {
		t.Errorf("the new Chinese title does not match: %v", got)
	}
	if got := search(cn, "柔软"); !slices.Equal(got, []int64{hoodie}) {
		t.Errorf("retitling lost the summary: %v", got)
	}
	s.Exec(`DELETE FROM commerce.translation_fields WHERE object_id = $1 AND locale = 'zh_CN'`, hoodie)
	if got := search(cn, "外套"); len(got) != 0 {
		t.Errorf("a deleted translation still matches: %v", got)
	}
	s.Exec(`UPDATE commerce.products SET title = 'Classic Cotton Sweatshirt' WHERE id = $1`, hoodie)
	if got := search(us, "hoodie"); len(got) != 0 {
		t.Errorf("the replaced title still matches: %v", got)
	}
	if got := search(de, "sweatshirt"); !slices.Equal(got, []int64{hoodie}) {
		t.Errorf("the new title does not match: %v", got)
	}
	s.Exec(`UPDATE commerce.product_variants SET status = 'publish' WHERE id = $1`, hidden)
	if got := search(us, "mug-l"); !slices.Equal(got, []int64{mug}) {
		t.Errorf("a published variant's SKU does not match: %v", got)
	}
	s.Exec(`DELETE FROM commerce.product_variants WHERE id = $1`, small)
	if got := search(us, "mug-s"); len(got) != 0 {
		t.Errorf("a deleted variant's SKU still matches: %v", got)
	}
	s.Exec(`DELETE FROM commerce.products WHERE id = $1`, wallet)
	if n := s.Count(`SELECT count(*) FROM commerce.translation_search_texts WHERE product_id = $1`, wallet); n != 0 {
		t.Errorf("%d search rows outlived their product", n)
	}
}
