package products

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/storefronturls"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// The replay sample of catalog-collections.md §2.3.
func sampleCategories(p []Product) []SourceCategory {
	return []SourceCategory{
		{ID: 13, Name: "Sale", Slug: "sale", Path: "/product-category/sale/", ProductIDs: []int64{p[1].ID, p[3].ID}},
		{ID: 12, ParentID: 11, Name: "Chairs", Slug: "chairs", Path: "/product-category/furniture/chairs/chairs/", ProductIDs: []int64{p[2].ID}},
		{ID: 11, ParentID: 10, Name: "Chairs", Slug: "chairs", Path: "/product-category/furniture/chairs/", ProductIDs: []int64{p[1].ID}},
		{ID: 10, Name: "Furniture", Slug: "furniture", Path: "/product-category/furniture/", ProductIDs: []int64{p[0].ID}},
	}
}

type convertedCollection struct {
	ID      int64
	Title   string
	Handle  string
	Mode    string
	Rules   bool
	Members []int64
}

func mappingFixture(t *testing.T) (*Service, audit.Actor, []Product) {
	t.Helper()
	s, a := catalogFixture(t)
	var items []Product
	for _, name := range []string{"Desk", "Stool", "Armchair", "Lamp", "Bench"} {
		items = append(items, makeItem(t, s, a, name))
	}
	return s, a, items
}

func readCollection(t *testing.T, s *Service, store uuid.UUID, id int64) convertedCollection {
	t.Helper()
	out := convertedCollection{ID: id}
	err := s.deps.DB.QueryRow(t.Context(), `SELECT coalesce(title,''),coalesce(slug,''),mode,
		coalesce(jsonb_typeof(rules)='object',false) OR EXISTS (SELECT FROM jsonb_array_elements(nullif(sources,'null')) s WHERE s->'rules' IS NOT NULL AND s->>'rules' IS NOT NULL),
		ARRAY(SELECT product_id FROM commerce.collection_products l WHERE l.collection_id=c.id ORDER BY product_id)::bigint[]
		FROM commerce.collections c WHERE id=$1`, id).Scan(&out.Title, &out.Handle, &out.Mode, &out.Rules, &out.Members)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func byCategory(rows []CategoryCollection) map[int64]CategoryCollection {
	out := map[int64]CategoryCollection{}
	for _, r := range rows {
		out[r.CategoryID] = r
	}
	return out
}

func count(t *testing.T, s *Service, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.deps.DB.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestEachSourceCategoryMapsToOneCollection(t *testing.T) {
	s, a, p := mappingFixture(t)
	source := uuid.New()
	empty := SourceCategory{ID: 14, Name: "Empty", Slug: "empty", Path: "/product-category/empty/"}
	rows, err := s.ConvertSourceCategories(t.Context(), a.StoreID, source, append(sampleCategories(p), empty))
	if err != nil || len(rows) != 5 {
		t.Fatal(rows, err)
	}
	seen := map[int64]bool{}
	for i, r := range rows {
		if !r.Created || r.CollectionID <= 0 || seen[r.CollectionID] || (i > 0 && rows[i-1].CategoryID >= r.CategoryID) {
			t.Fatalf("row %d: %+v", i, rows)
		}
		seen[r.CollectionID] = true
		c := readCollection(t, s, a.StoreID, r.CollectionID)
		if c.Mode != "manual" || c.Rules {
			t.Fatalf("category %d became a rule collection: %+v", r.CategoryID, c)
		}
		id, ok, e := s.SourceCategoryCollection(t.Context(), a.StoreID, source, r.CategoryID)
		if e != nil || !ok || id != r.CollectionID {
			t.Fatalf("lookup of %d: %d %v %v", r.CategoryID, id, ok, e)
		}
	}
	if c := readCollection(t, s, a.StoreID, byCategory(rows)[14].CollectionID); c.Handle != "empty" || len(c.Members) != 0 {
		t.Fatalf("empty category: %+v", c)
	}
	if n := count(t, s, `SELECT count(*) FROM commerce.conversion_receipts WHERE source_id=$1`, source); n != 5 {
		t.Fatalf("%d receipts", n)
	}
	// Another source and an unknown category have no collection; nothing falls back to a slug.
	if _, ok, e := s.SourceCategoryCollection(t.Context(), a.StoreID, uuid.New(), 10); e != nil || ok {
		t.Fatal("another source resolved", e)
	}
	if _, ok, e := s.SourceCategoryCollection(t.Context(), a.StoreID, source, 99); e != nil || ok {
		t.Fatal("unknown category resolved", e)
	}
	// A category the source shows under several parents is still one category: a run that
	// reports it under another parent keeps its collection and only adds memberships.
	moved := sampleCategories(p)
	moved[0].ParentID = 10
	again, err := s.ConvertSourceCategories(t.Context(), a.StoreID, source, moved)
	if err != nil || len(again) != 4 {
		t.Fatal(again, err)
	}
	for _, r := range again {
		if r.Created || r.CollectionID != byCategory(rows)[r.CategoryID].CollectionID {
			t.Fatalf("a second parent made another collection: %+v", again)
		}
	}
	if c := readCollection(t, s, a.StoreID, byCategory(rows)[10].CollectionID); !slices.Equal(c.Members, []int64{p[0].ID, p[1].ID, p[2].ID, p[3].ID}) {
		t.Fatalf("the second parent did not gain the category's products: %+v", c)
	}
	// The same category numbers of a second source are other categories.
	other, err := s.ConvertSourceCategories(t.Context(), a.StoreID, uuid.New(), []SourceCategory{{ID: 10, Name: "Furniture", Slug: "furniture", Path: "/product-category/furniture/"}})
	if err != nil || len(other) != 1 || !other[0].Created || seen[other[0].CollectionID] {
		t.Fatal(other, err)
	}
	if c := readCollection(t, s, a.StoreID, other[0].CollectionID); c.Handle != "furniture-2" {
		t.Fatalf("second source: %+v", c)
	}
}

func TestSameSlugParentChildAndExistingCollectionDoNotCollide(t *testing.T) {
	s, a, p := mappingFixture(t)
	var merchant int64
	if err := s.deps.DB.QueryRow(t.Context(), `INSERT INTO commerce.collections(title,slug,mode,storefront_visible,sort_order,sources)
		VALUES('Sale','sale','manual',true,'title_asc',jsonb_build_array(jsonb_build_object('product_ids',jsonb_build_array($1::bigint),'excluded_product_ids','[]'::jsonb))) RETURNING id`, p[4].ID).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	if _, err := s.deps.DB.Exec(t.Context(), `INSERT INTO commerce.collection_products(collection_id,product_id,position,manual) VALUES($1,$2,1,true)`, merchant, p[4].ID); err != nil {
		t.Fatal(err)
	}
	source := uuid.New()
	// Reserved and empty handles take a suffix too.
	extra := []SourceCategory{
		{ID: 20, Name: "All", Slug: "all", Path: "/product-category/all/"},
		{ID: 21, Name: "!!!", Slug: "!!!", Path: "/product-category/x/"},
	}
	rows, err := s.ConvertSourceCategories(t.Context(), a.StoreID, source, append(sampleCategories(p), extra...))
	if err != nil {
		t.Fatal(err)
	}
	got := byCategory(rows)
	for id, want := range map[int64]string{10: "furniture", 11: "chairs", 12: "chairs-2", 13: "sale-2", 20: "all-2", 21: "collection"} {
		c := readCollection(t, s, a.StoreID, got[id].CollectionID)
		if c.Handle != want || got[id].CollectionID == merchant {
			t.Errorf("category %d: handle %q, want %q", id, c.Handle, want)
		}
	}
	if c := readCollection(t, s, a.StoreID, merchant); c.Title != "Sale" || c.Handle != "sale" || !slices.Equal(c.Members, []int64{p[4].ID}) {
		t.Fatalf("the merchant's collection was taken over: %+v", c)
	}
	// The result does not depend on the order of the input.
	other := uuid.New()
	reversed := append(sampleCategories(p), extra...)
	slices.Reverse(reversed)
	again, err := s.ConvertSourceCategories(t.Context(), a.StoreID, other, reversed)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]string{10: "furniture-2", 11: "chairs-3", 12: "chairs-4", 13: "sale-3"} {
		if c := readCollection(t, s, a.StoreID, byCategory(again)[id].CollectionID); c.Handle != want {
			t.Errorf("second source category %d: handle %q, want %q", id, c.Handle, want)
		}
	}
}

func TestReimportKeepsTheSameCollections(t *testing.T) {
	s, a, p := mappingFixture(t)
	source := uuid.New()
	first, err := s.ConvertSourceCategories(t.Context(), a.StoreID, source, sampleCategories(p))
	if err != nil {
		t.Fatal(err)
	}
	total := count(t, s, `SELECT count(*) FROM commerce.collections WHERE true`)
	// The merchant renames one collection and deletes another between runs.
	chairs, sale := byCategory(first)[11].CollectionID, byCategory(first)[13].CollectionID
	if _, err = s.deps.DB.Exec(t.Context(), `UPDATE commerce.collections SET title='Seating',slug='seating' WHERE id=$1`, chairs); err != nil {
		t.Fatal(err)
	}
	if _, err = s.deps.DB.Exec(t.Context(), `DELETE FROM commerce.collections WHERE id=$1`, sale); err != nil {
		t.Fatal(err)
	}
	renamed := sampleCategories(p)
	for i := range renamed {
		renamed[i].Name, renamed[i].Slug = "Renamed in the source", "renamed"
	}
	again, err := s.ConvertSourceCategories(t.Context(), a.StoreID, source, renamed)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range again {
		if r.Created || r.CollectionID != first[i].CollectionID || r.CategoryID != first[i].CategoryID {
			t.Fatalf("replay changed the mapping: %+v then %+v", first, again)
		}
	}
	if n := count(t, s, `SELECT count(*) FROM commerce.collections WHERE true`); n != total-1 {
		t.Fatalf("replay created or recreated a collection: %d, had %d", n, total)
	}
	if c := readCollection(t, s, a.StoreID, chairs); c.Title != "Seating" || c.Handle != "seating" {
		t.Fatalf("replay overwrote the merchant's edit: %+v", c)
	}
	if n := count(t, s, `SELECT count(*) FROM commerce.conversion_receipts WHERE source_id=$1`, source); n != 4 {
		t.Fatalf("%d receipts", n)
	}
	// A conflicting replay is refused and changes nothing.
	moved := sampleCategories(p)
	moved[3].Path = "/product-category/home/"
	if _, err = s.ConvertSourceCategories(t.Context(), a.StoreID, source, moved); !errors.Is(err, storefronturls.ErrConversionConflict) {
		t.Fatalf("a category with another path: %v", err)
	}
	taken := []SourceCategory{{ID: 30, Name: "New", Slug: "new", Path: "/product-category/furniture/"}}
	if _, err = s.ConvertSourceCategories(t.Context(), a.StoreID, source, taken); !errors.Is(err, storefronturls.ErrConversionConflict) {
		t.Fatalf("a path of another category: %v", err)
	}
	if n := count(t, s, `SELECT count(*) FROM commerce.collections WHERE true`); n != total-1 {
		t.Fatalf("a refused run wrote collections: %d", n)
	}
	// An invalid run is refused whole.
	for name, bad := range map[string][]SourceCategory{
		"cycle":           {{ID: 40, ParentID: 41, Name: "A", Slug: "a", Path: "/a/"}, {ID: 41, ParentID: 40, Name: "B", Slug: "b", Path: "/b/"}},
		"repeated id":     {{ID: 40, Name: "A", Slug: "a", Path: "/a/"}, {ID: 40, Name: "B", Slug: "b", Path: "/b/"}},
		"repeated path":   {{ID: 40, Name: "A", Slug: "a", Path: "/a/"}, {ID: 41, Name: "B", Slug: "b", Path: "/a/"}},
		"unknown product": {{ID: 40, Name: "A", Slug: "a", Path: "/a/", ProductIDs: []int64{p[4].ID + 1000}}},
		"invalid path":    {{ID: 40, Name: "A", Slug: "a", Path: "a"}},
		"no name":         {{ID: 40, Slug: "a", Path: "/a/"}},
		"no id":           {{Name: "A", Slug: "a", Path: "/a/"}},
	} {
		if rows, e := s.ConvertSourceCategories(t.Context(), a.StoreID, source, bad); e == nil {
			t.Errorf("%s accepted: %+v", name, rows)
		}
	}
	if n := count(t, s, `SELECT count(*) FROM commerce.conversion_receipts WHERE source_id=$1`, source); n != 4 {
		t.Fatalf("a refused run wrote receipts: %d", n)
	}
}

func TestParentCollectionHoldsDescendantProducts(t *testing.T) {
	s, a, p := mappingFixture(t)
	source := uuid.New()
	rows, err := s.ConvertSourceCategories(t.Context(), a.StoreID, source, sampleCategories(p))
	if err != nil {
		t.Fatal(err)
	}
	got := byCategory(rows)
	want := map[int64][]int64{
		10: {p[0].ID, p[1].ID, p[2].ID},
		11: {p[1].ID, p[2].ID},
		12: {p[2].ID},
		13: {p[1].ID, p[3].ID},
	}
	for id, members := range want {
		if c := readCollection(t, s, a.StoreID, got[id].CollectionID); !slices.Equal(c.Members, members) {
			t.Errorf("category %d holds %v, want %v", id, c.Members, members)
		}
	}
	// The merchant removes a product from the parent and adds one of their own.
	parent := got[10].CollectionID
	version := func() string {
		rows, e := s.Collections(t.Context(), a.StoreID, p[0].ID)
		if e != nil {
			t.Fatal(e)
		}
		for _, r := range rows {
			if r.ID == parent {
				return r.Version
			}
		}
		t.Fatal("parent collection lost its direct product")
		return ""
	}
	if _, err = s.SetCollection(t.Context(), a, p[3].ID, parent, version(), true); err != nil {
		t.Fatal(err)
	}
	// A later run adds what the source assigns since and removes nothing.
	later := sampleCategories(p)
	later[1].ProductIDs = append(later[1].ProductIDs, p[4].ID)
	if _, err = s.ConvertSourceCategories(t.Context(), a.StoreID, source, later); err != nil {
		t.Fatal(err)
	}
	want[10] = []int64{p[0].ID, p[1].ID, p[2].ID, p[3].ID, p[4].ID}
	want[11] = []int64{p[1].ID, p[2].ID, p[4].ID}
	want[12] = []int64{p[2].ID, p[4].ID}
	for id, members := range want {
		if c := readCollection(t, s, a.StoreID, got[id].CollectionID); !slices.Equal(c.Members, members) {
			t.Errorf("after the later run category %d holds %v, want %v", id, c.Members, members)
		}
	}
	// A category whose parent is not in the input is a top-level category.
	orphan, err := s.ConvertSourceCategories(t.Context(), a.StoreID, uuid.New(), []SourceCategory{{ID: 5, ParentID: 4, Name: "Orphan", Slug: "orphan", Path: "/product-category/gone/orphan/", ProductIDs: []int64{p[0].ID}}})
	if err != nil || len(orphan) != 1 {
		t.Fatal(orphan, err)
	}
	if c := readCollection(t, s, a.StoreID, orphan[0].CollectionID); c.Handle != "orphan" || !slices.Equal(c.Members, []int64{p[0].ID}) {
		t.Fatalf("orphan: %+v", c)
	}
}

// The store holds no category rule or fact (catalog-collections.md §6): no table or column for
// one, and a stored condition that still names a category selects nothing.
func TestNoCategoryRuleOrFactRemains(t *testing.T) {
	s, a, p := mappingFixture(t)
	if n := count(t, s, `SELECT count(*) FROM information_schema.tables WHERE table_schema IN ('public','commerce') AND table_name ~ 'categor|taxonom'`); n != 0 {
		t.Fatalf("%d category tables", n)
	}
	rows, err := s.deps.DB.Query(t.Context(), `SELECT table_name||'.'||column_name FROM information_schema.columns
		WHERE table_schema IN ('public','commerce') AND column_name ~ 'categor|taxonom' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var columns []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		columns = append(columns, name)
	}
	// A source system's category ID, the Woo mirror's copy and a typeface classification.
	if want := []string{"conversion_receipts.category_id", "font_families.category"}; !slices.Equal(columns, want) {
		t.Fatalf("category columns %v, want %v", columns, want)
	}
	var id int64
	if err = s.deps.DB.QueryRow(t.Context(), `INSERT INTO commerce.collections(title,slug,mode,storefront_visible,sort_order,sources)
		VALUES('Legacy','legacy','automated',true,'title_asc',$1::jsonb) RETURNING id`,
		`[{"product_ids":[],"excluded_product_ids":[],"rules":{"match":"any","conditions":[
			{"field":"category","operator":"eq","value":"3"},{"field":"category_tree","operator":"eq","value":"3"},
			{"field":"category","operator":"neq","value":"3"},{"field":"taxonomy_category_id","operator":"eq","value":"aa"}]}}]`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err = sqlc.New(s.deps.DB).RecomputeCollectionMembers(t.Context(), sqlc.RecomputeCollectionMembersParams{Collections: []int64{id}, Products: []int64{0}, NativeSource: a.StoreID}); err != nil {
		t.Fatal(err)
	}
	if c := readCollection(t, s, a.StoreID, id); len(c.Members) != 0 || len(p) == 0 {
		t.Fatalf("a category condition selected products: %+v", c)
	}
}
