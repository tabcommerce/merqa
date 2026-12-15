package storefronturls

import (
	"context"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/platform/pgtest"
)

func freeRedirectRoutes(_ context.Context, _ pgx.Tx, _ RedirectScope, paths []string) (map[string]RouteUse, error) {
	m := make(map[string]RouteUse)
	for _, p := range paths {
		m[p] = RouteVacant
	}
	return m, nil
}

func TestRedirectIdentityExportRecovery(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	s := RedirectScope{pgtest.Store(t, db), uuid.New()}
	destDB := pgtest.IsolatedPool(t)
	dest := RedirectScope{pgtest.Store(t, destDB), s.SourceID}
	ref := RedirectResource{"product", "71"}
	visible := "/products/hat"
	ed := RedirectEditor{DB: db, Routes: freeRedirectRoutes, Canonicals: func(_ context.Context, _ pgx.Tx, scope RedirectScope, refs []RedirectResource) (map[RedirectResource]string, error) {
		if scope.SourceID != s.SourceID || len(refs) != 1 || refs[0] != ref {
			return nil, ErrRedirectUnavailable
		}
		return map[RedirectResource]string{ref: visible}, nil
	}}
	start, e := ed.Get(ctx, s, List{})
	if e != nil {
		t.Fatal(e)
	}
	alias, e := ed.RecordAlias(ctx, s, "/old-hat", ref, start.Version, uuid.NewString())
	if e != nil || len(alias.Redirects) != 1 || alias.Redirects[0].Target != visible {
		t.Fatalf("record alias: %+v %v", alias, e)
	}
	visible = ""
	got, e := ed.Get(ctx, s, List{})
	if e != nil || got.Redirects[0].Target != "" {
		t.Fatalf("hidden: %+v %v", got, e)
	}
	got, e = ed.Change(ctx, s, "redirect", Mutation{Key: uuid.NewString(), Version: got.Version, Source: "/old-shop", Target: "https://other.test/shop?q=1"})
	if e != nil {
		t.Fatal(e)
	}
	batch := func(scope RedirectScope) (RedirectArchiveScope, []Redirect) {
		t.Helper()
		pool := db
		if scope == dest {
			pool = destDB
		}
		scopes, e := ExportRedirectScopes(ctx, pool, scope.StoreID, uuid.Nil)
		if e != nil || len(scopes) != 1 || scopes[0].SourceID != scope.SourceID {
			t.Fatalf("scopes: %+v %v", scopes, e)
		}
		rows, e := ExportRedirectRows(ctx, pool, scope, 0)
		if e != nil {
			t.Fatal(e)
		}
		return scopes[0], rows
	}
	header, rows := batch(s)
	if header.Revision != 2 || header.LastID != 2 || len(rows) != 2 || rows[0].Target != "" || rows[0].ResourceID != "71" || rows[0].Kind != "product" {
		t.Fatalf("lossy export: %+v %+v", header, rows)
	}
	restore := func(data []Redirect) error {
		return pgx.BeginFunc(ctx, destDB, func(tx pgx.Tx) error {
			return RestoreRedirects(ctx, tx, dest.StoreID, header, func() ([]Redirect, error) {
				if len(data) == 0 {
					return nil, io.EOF
				}
				rows := data[:1]
				data = data[1:]
				return rows, nil
			})
		})
	}
	bad := append([]Redirect(nil), rows...)
	bad[1].Target = "/old-hat"
	if e = restore(bad); !errors.Is(e, ErrRedirectChain) {
		t.Fatalf("restored chain: %v", e)
	}
	if e = restore(rows); e != nil {
		t.Fatal(e)
	}
	if e = restore(rows); e == nil {
		t.Fatal("overwrote non-pristine namespace")
	}
	recovered, again := batch(dest)
	if recovered != header || !reflect.DeepEqual(again, rows) {
		t.Fatalf("re-export: %+v %+v", recovered, again)
	}
	visible = "/products/renamed"
	ed.DB = destDB
	read, e := ed.Get(ctx, dest, List{ID: "1"})
	if e != nil || len(read.Redirects) != 1 || read.Redirects[0].Target != visible {
		t.Fatalf("renamed identity: %+v %v", read, e)
	}
	read, e = ed.Change(ctx, dest, "update", Mutation{ID: "1", Source: "/old-hat", Target: "/fixed", Version: read.Version, Key: uuid.NewString()})
	if e != nil || read.Redirects[0].Kind != "manual" || read.Redirects[0].ResourceID != "0" {
		t.Fatalf("edit automatic: %+v %v", read, e)
	}
}

func TestConcurrentReverseRedirectsAndSequentialImport(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	s := RedirectScope{pgtest.Store(t, db), uuid.New()}
	ed := RedirectEditor{DB: db, Routes: freeRedirectRoutes}
	start, e := ed.Get(ctx, s, List{})
	if e != nil {
		t.Fatal(e)
	}
	gate := make(chan struct{})
	done := make(chan error, 2)
	for _, pair := range []ImportRow{{"/a", "/b"}, {"/%62", "/a?q=1"}} {
		go func() {
			<-gate
			_, err := ed.Change(ctx, s, "redirect", Mutation{Source: pair.Source, Target: pair.Target, Key: uuid.NewString(), Version: start.Version})
			done <- err
		}()
	}
	close(gate)
	good, stale := 0, 0
	for range 2 {
		err := <-done
		if err == nil {
			good++
		} else if errors.Is(err, ErrRedirectVersion) {
			stale++
		} else {
			t.Fatal(err)
		}
	}
	if good != 1 || stale != 1 {
		t.Fatalf("commits=%d stale=%d", good, stale)
	}
	state, e := ed.Get(ctx, s, List{})
	if e != nil || len(state.Redirects) != 1 {
		t.Fatalf("race state %+v %v", state, e)
	}
	edge := state.Redirects[0]
	_, e = ed.Change(ctx, s, "redirect", Mutation{Source: map[string]string{"/a": "/b", "/b": "/a"}[edge.Source], Target: edge.Source, Key: uuid.NewString(), Version: state.Version})
	if !errors.Is(e, ErrRedirectChain) {
		t.Fatalf("reverse retry: %v", e)
	}
	m := Mutation{Version: state.Version, Key: uuid.NewString(), Overwrite: true, Rows: []ImportRow{{"/c", "/d"}, {"/d", "/e"}, {"/%63", "https://other.test"}, {"/d", "/e"}, {"/e", "/d"}}}
	got, e := ed.Change(ctx, s, "import", m)
	if e != nil || got.Import == nil || got.Import.Created != 2 || got.Import.Replaced != 1 || len(got.Import.Failed) != 2 || got.Import.Failed[0].Row != 2 || got.Import.Failed[1].Row != 5 {
		t.Fatalf("import: %+v %v", got, e)
	}
	if _, e = db.Exec(ctx, `UPDATE commerce.storefront_redirect_receipts SET expires_at=now() WHERE source_id=$1 AND key=$2`, s.SourceID, m.Key); e != nil {
		t.Fatal(e)
	}
	if _, e = ed.Change(ctx, s, "import", m); !errors.Is(e, ErrRedirectVersion) {
		t.Fatalf("expired receipt replayed: %v", e)
	}
}
