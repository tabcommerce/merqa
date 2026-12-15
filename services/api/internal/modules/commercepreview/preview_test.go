package commercepreview

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
	themerefs "tabcommerce.io/themeproto/refs"
)

// previewSession commits a live editor preview of a new theme of the store.
func previewSession(t *testing.T, db *pgxpool.Pool, store uuid.UUID, ttl string) uuid.UUID {
	t.Helper()
	themeID, session := uuid.New(), uuid.New()
	if _, err := db.Exec(t.Context(), `INSERT INTO themes(id,name,role) VALUES($1,'Preview','unpublished')`, themeID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO preview_sessions(id,theme_id,token_hash,kind,expires_at) VALUES($1,$2,sha256($3::bytea),'editor',now()+($4::text)::interval)`, session, themeID, session[:], ttl); err != nil {
		t.Fatal(err)
	}
	return session
}

func describe(s Sample) string {
	parts := make([]string, len(s.Entries))
	for i, e := range s.Entries {
		parts[i] = fmt.Sprintf("%s:%s", e.Kind, pickText(e.Handle, e.Title))
	}
	return strings.Join(parts, " ")
}

func pickText(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// The sample of a preview is read from the store's own rows: no connection row, no mirror row and no remote
// read exist for this store.
func TestSampleIsBuiltFromTheStoresOwnRows(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	other := pgtest.IsolatedPool(t)
	s := &Service{DB: db}
	session := previewSession(t, db, store, "2 hours")

	var mug, shirt, draft, hidden, page, privatePage, menu, collection int64
	scan := func(dest *int64, sql string, args ...any) {
		t.Helper()
		if err := db.QueryRow(ctx, sql, args...).Scan(dest); err != nil {
			t.Fatal(err)
		}
	}
	scan(&mug, `INSERT INTO commerce.products(title,slug,product_kind,status,regular_price,created_at) VALUES('Mug','mug','simple','active',12,now()-interval '2 days') RETURNING id`)
	scan(&shirt, `INSERT INTO commerce.products(title,slug,product_kind,status,created_at) VALUES('Shirt','shirt','variable','active',now()-interval '1 day') RETURNING id`)
	scan(&draft, `INSERT INTO commerce.products(title,slug,product_kind,status) VALUES('Draft','draft','simple','draft') RETURNING id`)
	scan(&hidden, `INSERT INTO commerce.products(title,slug,product_kind,status,online_store) VALUES('Hidden','hidden','simple','active',false) RETURNING id`)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.product_variants(product_id,title,regular_price,position,status) VALUES($1,'Small',20,1,'publish'), ($1,'Large',22,2,'publish'), ($1,'Unlisted',22,3,'private')`, shirt); err != nil {
		t.Fatal(err)
	}
	scan(&page, `INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES('page','About','about','publish') RETURNING id`)
	scan(&privatePage, `INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES('page','Internal','internal','private') RETURNING id`)
	scan(&menu, `INSERT INTO commerce.menus(title,handle,items) VALUES('Main','main','[]') RETURNING id`)
	scan(&collection, `INSERT INTO commerce.collections(title,slug,mode) VALUES('Summer','summer','manual') RETURNING id`)
	// Another store's catalog never enters the sample.
	if _, err := other.Exec(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status) VALUES('Foreign','foreign','simple','active')`); err != nil {
		t.Fatal(err)
	}
	ref := func(kind string, id int64) themerefs.Ref { return themerefs.Ref{Kind: kind, ID: fmt.Sprint(id)} }

	// A template that names no product takes the newest visible products, their published variants and the menus.
	sample, err := s.Open(ctx, store, session, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := describe(sample); got != "menu:main product:mug product:shirt variation:Small variation:Large" || !sample.Discovered || sample.Empty() || len(sample.Missing) != 0 {
		t.Fatalf("discovered sample: %s %+v", got, sample)
	}
	for _, e := range sample.Entries {
		if e.Kind == "variation" && e.Parent != shirt {
			t.Fatalf("variation of %d, want %d", e.Parent, shirt)
		}
	}

	// A template's own references are looked up exactly; what a shopper cannot see is reported, not sampled.
	refs := []themerefs.Ref{ref("product", mug), ref("product", draft), ref("product", hidden), ref("page", page), ref("page", privatePage),
		ref("collection", collection), ref("menu", menu), ref("product", mug), {Kind: "image", ID: "7"}, {Kind: "menu", ID: "main-menu"}}
	sample, err = s.Open(ctx, store, session, refs)
	if err != nil {
		t.Fatal(err)
	}
	if got := describe(sample); got != "collection:summer content:about menu:main product:mug" || sample.Discovered {
		t.Fatalf("referenced sample: %s", got)
	}
	if len(sample.Missing) != 3 || sample.Missing[0] != ref("product", draft) || sample.Missing[1] != ref("product", hidden) || sample.Missing[2] != ref("page", privatePage) {
		t.Fatalf("missing references: %+v", sample.Missing)
	}
}

// A store with an empty catalog opens its preview: the sample has no product and reports it.
func TestSampleOfAnEmptyCatalog(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	s := &Service{DB: db}
	sample, err := s.Open(t.Context(), store, previewSession(t, db, store, "2 hours"), []themerefs.Ref{{Kind: "product", ID: "12"}})
	if err != nil {
		t.Fatal(err)
	}
	if !sample.Empty() || len(sample.Entries) != 0 || sample.Entries == nil || len(sample.Missing) != 1 {
		t.Fatalf("empty catalog sample: %+v", sample)
	}
	if sample, err = s.Open(t.Context(), store, previewSession(t, db, store, "2 hours"), nil); err != nil || !sample.Empty() || !sample.Discovered {
		t.Fatalf("empty discovered sample: %+v %v", sample, err)
	}
}

func TestSampleNeedsALivePreviewOfTheStore(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	peerDB := pgtest.IsolatedPool(t)
	peer := &Service{DB: peerDB}
	store, other := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	s := &Service{DB: db}
	live := previewSession(t, db, store, "2 hours")
	for name, c := range map[string]struct{ store, session uuid.UUID }{

		"expired session": {store, previewSession(t, db, store, "-1 second")},
		"unknown session": {store, uuid.New()},
	} {
		if _, err := s.Open(ctx, c.store, c.session, nil); !errors.Is(err, ErrNotAdmitted) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := peer.Open(ctx, other, live, nil); !errors.Is(err, ErrNotAdmitted) {
		t.Fatalf("foreign preview: %v", err)
	}
	if _, err := db.Exec(ctx, `UPDATE stores SET billing_paused=true WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(ctx, store, live, nil); !errors.Is(err, ErrNotAdmitted) {
		t.Fatalf("paused store: %v", err)
	}
	if _, err := peer.Open(context.Background(), other, previewSession(t, peerDB, other, "2 hours"), nil); err != nil {
		t.Fatalf("another store was refused: %v", err)
	}
}
