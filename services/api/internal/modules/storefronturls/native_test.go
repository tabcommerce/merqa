package storefronturls

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

// TestRedirectsOfAStoreWithoutAConnectionAreWhatTheStorefrontReads: the store has no woo_connections row.
// The service, running as the API role, saves a redirect under the store's own source, where the
// Storefront's redirect lookup finds it; which paths are taken, and where an automatic redirect leads, come
// from the store's own products, collections and content.
func TestRedirectsOfAStoreWithoutAConnectionAreWhatTheStorefrontReads(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	peerDB := pgtest.IsolatedPool(t)
	store, other := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	run := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func(query string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := db.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	run(`INSERT INTO commerce.products(id,title,slug,status,product_kind,online_store) VALUES(11,'Hat','hat','active','simple',NULL), (12,'Secret','secret','draft','simple',NULL), (13,'Offline','offline','active','simple',false)`)
	collection := id(`INSERT INTO commerce.collections(title,slug,mode,storefront_visible) VALUES('Summer','summer','manual',true) RETURNING id`)
	page := id(`INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES('page','About','about','publish') RETURNING id`)
	blog := id(`INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES('blog','News','news','publish') RETURNING id`)
	article := id(`INSERT INTO commerce.content_entries(kind,blog_id,title,slug,status) VALUES('article',$1,'Launch','launch','publish') RETURNING id`, blog)
	run(`INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES('page','Draft','draft-page','draft')`)
	run(`INSERT INTO commerce.conversion_receipts(source_id,category_id,collection_id,original_path) VALUES($1,5,$2,'/product-category/shoes')`, store, collection)

	var connections int
	if err := db.QueryRow(ctx, `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&connections); err != nil || connections != 0 {
		t.Fatalf("the store must have no connection row: %d %v", connections, err)
	}
	if _, err := peerDB.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(14,'Foreign','foreign','active','simple')`); err != nil {
		t.Fatal(err)
	}
	ed := RedirectEditor{DB: roletest.Committed(t, db, "../../../../../db/roles/api.sql", "redirects_native_"), Routes: NativeRoutes, Canonicals: NativeCanonicals}
	svc := New(Deps{Editor: ed, Record: func(context.Context, audit.Actor, audit.Write, error) {}})
	actor := audit.Actor{StoreID: store}
	snap, err := svc.Get(ctx, store, List{})
	if err != nil || len(snap.Redirects) != 0 {
		t.Fatalf("a store without a connection reads its redirects: %+v %v", snap, err)
	}
	change := func(source, target string) error {
		t.Helper()
		got, err := svc.Change(ctx, actor, "redirect", Mutation{Source: source, Target: target, Version: snap.Version, Key: uuid.NewString()})
		if err == nil {
			snap = got
		}
		return err
	}
	if err := change("/old-hat", "/products/hat"); err != nil {
		t.Fatal(err)
	}
	// The Storefront's lookup (its RedirectCandidate statement): by store and path, whatever the source.
	storefront := func(path string) (kind string, resource int64, target string, found bool) {
		t.Helper()
		err := db.QueryRow(ctx, `SELECT kind,resource_id,target FROM commerce.storefront_redirects
WHERE source_path=$1
ORDER BY id LIMIT 1`, path).Scan(&kind, &resource, &target)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		return kind, resource, target, err == nil
	}
	if kind, _, target, ok := storefront("/old-hat"); !ok || kind != "manual" || target != "/products/hat" {
		t.Fatalf("the storefront does not read the saved redirect: %q %q %v", kind, target, ok)
	}
	var sources []uuid.UUID
	rows, err := db.Query(ctx, `SELECT source_id FROM commerce.storefront_redirects WHERE true UNION SELECT source_id FROM commerce.storefront_redirect_versions WHERE true`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s uuid.UUID
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		sources = append(sources, s)
	}
	if rows.Err() != nil || len(sources) != 1 || sources[0] != nativesource.ID(store) {
		t.Fatalf("redirects belong under the store's own source: %v %v", sources, rows.Err())
	}

	// What the storefront serves at a path is occupied; what it does not serve is free.
	for _, taken := range []string{"/products/hat", "/collections/summer", "/pages/about", "/blogs/news", "/blogs/news/launch"} {
		if err := change(taken, "/elsewhere"); !errors.Is(err, ErrRedirectOccupied) {
			t.Errorf("%s: %v, want occupied", taken, err)
		}
	}
	for _, free := range []string{"/about", "/news", "/news/launch", "/products/secret", "/products/offline", "/products/foreign", "/pages/draft-page", "/blogs/news/missing", "/product-category/shoes"} {
		if err := change(free, "/pages/about"); err != nil {
			t.Errorf("%s: %v, want saved", free, err)
		}
	}
	if _, _, target, ok := storefront("/product-category/shoes"); !ok || target != "/pages/about" {
		t.Fatalf("an explicit redirect handles the path: %q %v", target, ok)
	}

	// An automatic redirect leads where the storefront serves its resource now.
	scope := RedirectScope{StoreID: store, SourceID: nativesource.ID(store)}
	for source, r := range map[string]RedirectResource{
		"/former-hat":     {"product", "11"},
		"/former-secret":  {"product", "12"},
		"/former-summer":  {"merqa_collection", strconv.FormatInt(collection, 10)},
		"/former-about":   {"page", strconv.FormatInt(page, 10)},
		"/former-launch":  {"post", strconv.FormatInt(article, 10)},
		"/former-foreign": {"product", "14"},
	} {
		got, err := ed.RecordAlias(ctx, scope, source, r, snap.Version, uuid.NewString())
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		snap = got
	}
	targets := func() map[string]string {
		t.Helper()
		got, err := svc.Get(ctx, store, List{First: "250"})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, r := range got.Redirects {
			out[r.Source] = r.Target
		}
		return out
	}
	got := targets()
	for source, want := range map[string]string{"/former-hat": "/products/hat", "/former-secret": "", "/former-summer": "/collections/summer", "/former-about": "/pages/about", "/former-launch": "/blogs/news/launch", "/former-foreign": ""} {
		if target, ok := got[source]; !ok || target != want {
			t.Errorf("%s leads to %q, want %q", source, target, want)
		}
	}
	if kind, resource, _, ok := storefront("/former-hat"); !ok || kind != "product" || resource != 11 {
		t.Fatalf("the storefront does not read the automatic redirect: %q %d %v", kind, resource, ok)
	}
	run(`UPDATE commerce.products SET slug='cap' WHERE id=11`)
	run(`UPDATE commerce.content_entries SET status='draft' WHERE id=$1`, blog)
	got = targets()
	if got["/former-hat"] != "/products/cap" || got["/former-launch"] != "" {
		t.Fatalf("automatic redirects do not follow the resource: %v", got)
	}

	// A connection row, were one left behind, changes nothing: it is not read.

	if after := targets(); len(after) != len(got) {
		t.Fatalf("a connection row changed the store's redirects: %v", after)
	}
	peer := New(Deps{Editor: RedirectEditor{DB: peerDB, Routes: NativeRoutes, Canonicals: NativeCanonicals}})
	if list, err := peer.Get(ctx, other, List{}); err != nil || len(list.Redirects) != 0 {
		t.Fatal(err)
	}
	if kind, _, _, ok := storefront("/old-hat"); !ok || kind != "manual" {
		t.Fatal("the saved redirect is gone")
	}
}
