package storefronturls

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/platform/pgtest"
)

func TestRedirectConcurrentReplayBumpsCacheOnce(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	s := RedirectScope{pgtest.Store(t, db), uuid.New()}
	ed := RedirectEditor{DB: db, Routes: freeRedirectRoutes}
	generation := func() int64 {
		t.Helper()
		var g int64
		if e := db.QueryRow(ctx, `SELECT generation FROM edge_cache_state WHERE true`).Scan(&g); e != nil {
			t.Fatal(e)
		}
		return g
	}
	g := generation()
	initial, e := ed.Get(ctx, s, List{})
	if e != nil {
		t.Fatal(e)
	}
	m := Mutation{Key: uuid.NewString(), Source: "/old", Target: "/final", Version: initial.Version}
	start := make(chan struct{})
	done := make(chan error, 4)
	for range 4 {
		go func() { <-start; _, err := ed.Change(ctx, s, "redirect", m); done <- err }()
	}
	close(start)
	for range 4 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if got := generation(); got != g+1 {
		t.Fatalf("cache generation = %d, want %d", got, g+1)
	}
}

func TestPGRedirectCASReplayAndIsolation(t *testing.T) {
	db := pgtest.Pool(t)
	ed := RedirectEditor{DB: db, Routes: func(_ context.Context, _ pgx.Tx, _ RedirectScope, paths []string) (map[string]RouteUse, error) {
		uses := make(map[string]RouteUse)
		for _, p := range paths {
			uses[p] = RouteVacant
		}
		uses["/products/hat"] = RouteCanonical
		delete(uses, "/unknown")
		return uses, nil
	}}
	s := RedirectScope{pgtest.Store(t, db), uuid.New()}
	peerDB := pgtest.IsolatedPool(t)
	other := RedirectScope{pgtest.Store(t, peerDB), s.SourceID}
	editor := func(scope RedirectScope) RedirectEditor {
		selected := ed
		if scope == other {
			selected.DB = peerDB
		}
		return selected
	}
	swapped := RedirectScope{s.StoreID, uuid.New()}
	ctx := t.Context()
	m := Mutation{Source: "/first", Target: "/landing?q=1", Key: uuid.NewString()}
	before := map[RedirectScope]string{}
	saved := map[RedirectScope]Snapshot{}
	for _, scope := range []RedirectScope{s, other, swapped} {
		ed := editor(scope)
		initial, err := ed.Get(ctx, scope, List{})
		if err != nil {
			t.Fatal(err)
		}
		before[scope] = initial.Version
		m.Version = initial.Version
		if scope != s && m.Version == before[s] {
			t.Fatal("old source/store version usable in a replacement namespace")
		}
		got, e := ed.Change(ctx, scope, "redirect", m)
		if e != nil || got.Version == initial.Version || len(got.Redirects) != 1 || got.Redirects[0].Source != "/first" || got.Redirects[0].Target != "/landing?q=1" {
			t.Fatalf("create %+v: %+v %v", scope, got, e)
		}
		saved[scope] = got
	}
	m.Version = before[s]
	if _, e := ed.Change(ctx, s, "redirect", Mutation{Key: uuid.NewString(), Version: before[s], Source: "/other", Target: "/landing"}); !errors.Is(e, ErrRedirectVersion) {
		t.Fatalf("stale: %v", e)
	}
	diff := m
	diff.Target = "/second"
	if _, e := ed.Change(ctx, s, "redirect", diff); !errors.Is(e, ErrRedirectIntent) {
		t.Fatalf("changed intent: %v", e)
	}
	for _, tc := range []struct {
		from, to string
		want     error
	}{{"/", "/x", ErrRedirectOccupied}, {"/collections/all", "/x", ErrRedirectOccupied}, {"/products/hat", "/x", ErrRedirectOccupied}, {"/unknown", "/x", ErrRedirectUnavailable}, {"/a", "/unknown", ErrRedirectUnavailable}, {"/landing", "/x", ErrRedirectChain}, {"/x", "/first", ErrRedirectChain}, {"/landing", "/first", ErrRedirectChain}, {"/same", "/%73ame?q=1", ErrRedirectChain}} {
		_, e := ed.Change(ctx, s, "redirect", Mutation{Version: saved[s].Version, Key: uuid.NewString(), Source: tc.from, Target: tc.to})
		if !errors.Is(e, tc.want) {
			t.Errorf("%s -> %s: %v want %v", tc.from, tc.to, e, tc.want)
		}
	}
	got, e := ed.Change(ctx, s, "delete", Mutation{Version: saved[s].Version, Key: uuid.NewString(), IDs: []string{"1"}})
	if e != nil || got.Version == saved[s].Version || len(got.Redirects) != 0 {
		t.Fatalf("delete: %+v %v", got, e)
	}
	replay, e := ed.Change(ctx, s, "redirect", m)
	if e != nil || !reflect.DeepEqual(replay, saved[s]) {
		t.Fatalf("replay: %+v %v", replay, e)
	}
	for _, scope := range []RedirectScope{other, swapped} {
		ed := editor(scope)
		got, e := ed.Get(ctx, scope, List{})
		if e != nil || !reflect.DeepEqual(got, saved[scope]) {
			t.Fatalf("foreign namespace: %+v %v", got, e)
		}
	}
}

func TestRedirectRefusalIsSettledButUnknownOccupancyIsRetryable(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	s := RedirectScope{pgtest.Store(t, db), uuid.New()}
	use := RouteCanonical
	ed := RedirectEditor{DB: db, Routes: func(_ context.Context, _ pgx.Tx, _ RedirectScope, p []string) (map[string]RouteUse, error) {
		return map[string]RouteUse{"/old": use}, nil
	}}
	start, e := ed.Get(ctx, s, List{})
	if e != nil {
		t.Fatal(e)
	}
	m := Mutation{Version: start.Version, Key: uuid.NewString(), Source: "/old", Target: "https://example.test"}
	if _, e = ed.Change(ctx, s, "redirect", m); !errors.Is(e, ErrRedirectOccupied) {
		t.Fatalf("first refusal: %v", e)
	}
	use = RouteVacant
	if _, e = ed.Change(ctx, s, "redirect", m); !errors.Is(e, ErrRedirectOccupied) {
		t.Fatalf("lost settled refusal: %v", e)
	}
	different := m
	different.Target = "https://else.test"
	if _, e = ed.Change(ctx, s, "redirect", different); !errors.Is(e, ErrRedirectIntent) {
		t.Fatalf("changed refused intent: %v", e)
	}
	if scopes, e := ExportRedirectScopes(ctx, db, s.StoreID, uuid.Nil); e != nil || len(scopes) != 0 {
		t.Fatalf("exported only a refusal: %+v %v", scopes, e)
	}
	m.Key = uuid.NewString()
	use = 0
	if _, e = ed.Change(ctx, s, "redirect", m); !errors.Is(e, ErrRedirectUnavailable) {
		t.Fatal(e)
	}
	use = RouteVacant
	if _, e = ed.Change(ctx, s, "redirect", m); e != nil {
		t.Fatalf("transient receipt blocked retry: %v", e)
	}
}
