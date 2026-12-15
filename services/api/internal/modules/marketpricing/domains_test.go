package marketpricing

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/markets"
	"tabcommerce.io/platform/pgtest"
)

func TestMarketDomainOwnership(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	other := pgtest.IsolatedPool(t)
	pgtest.Store(t, other)
	ctx := context.Background()
	for _, r := range []struct {
		host, kind string
		other      bool
	}{{"eu.example.com", "custom", false}, {"foreign.example.com", "custom", true}, {"store.platform.test", "platform", false}} {
		db := pool
		if r.other {
			db = other
		}
		if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind)VALUES($1,$2)`, r.host, r.kind); err != nil {
			t.Fatal(err)
		}
	}
	svc := NewPolicy(markets.PolicyDeps{DB: pool})
	for _, host := range []string{"foreign.example.com", "store.platform.test", "https://eu.example.com", "missing.example.com"} {
		if err := svc.validateDomains(ctx, store, []Market{{Domain: host}}); !errors.Is(err, ErrDomain) {
			t.Fatalf("accepted %s: %v", host, err)
		}
	}
	if err := svc.validateDomains(ctx, store, []Market{{Domain: "eu.example.com"}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.validateDomains(ctx, store, []Market{{Domain: "eu.example.com"}, {Domain: "eu.example.com"}}); !errors.Is(err, ErrDomain) {
		t.Fatal("duplicate domain accepted")
	}
	if err := svc.validateDomains(ctx, store, []Market{{Domain: "eu.example.com"}, {Domain: "eu.example.com", Inheritance: &MarketInheritance{DomainLanguage: "inherit"}}}); err != nil {
		t.Fatalf("inherited owned domain: %v", err)
	}
	if err := svc.validateDomains(ctx, store, []Market{{Domain: ""}, {Domain: "withdrawn.example.com", Inheritance: &MarketInheritance{DomainLanguage: "inherit"}}}); err != nil {
		t.Fatalf("inherited draft is recomputed from its verified source: %v", err)
	}
	// The store's primary domain serves the primary market; no market takes it as its own.
	for _, statement := range []string{`UPDATE domains SET is_primary=false WHERE is_primary`, `UPDATE domains SET is_primary=true WHERE host='eu.example.com'`} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.validateDomains(ctx, store, []Market{{Domain: "eu.example.com"}}); !errors.Is(err, ErrDomain) {
		t.Fatal("primary domain accepted for a market")
	}
	if _, err := pool.Exec(ctx, `UPDATE domains SET is_primary=false WHERE host='eu.example.com'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM domains WHERE host='eu.example.com'`); err != nil {
		t.Fatal(err)
	}
	if err := svc.validateDomains(ctx, store, []Market{{Domain: "eu.example.com"}}); !errors.Is(err, ErrDomain) {
		t.Fatal("withdrawn domain accepted")
	}
}

// A custom domain a saved market is served on is recorded, so it keeps serving instead of redirecting
// to the primary domain; a domain no market uses any more goes back to redirecting.
func TestRecordMarketDomains(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	ctx := context.Background()
	suffix := store.String()[:8] + ".example.com"
	eu, ca := "eu-"+suffix, "ca-"+suffix
	if _, err := pool.Exec(ctx, `INSERT INTO domains(host,kind)VALUES($1,'custom'), ($2,'custom')`, eu, ca); err != nil {
		t.Fatal(err)
	}
	served := func() map[string]bool {
		rows, err := pool.Query(ctx, `SELECT host, serves_market FROM domains WHERE true`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]bool{}
		for rows.Next() {
			var h string
			var s bool
			_ = rows.Scan(&h, &s)
			out[h] = s
		}
		return out
	}
	svc := NewPolicy(markets.PolicyDeps{DB: pool})
	record := func(rows []Market) error {
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return svc.SaveDomains(ctx, tx, rows) })
	}
	if err := record([]Market{{Domain: eu}, {Domain: eu, Inheritance: &MarketInheritance{DomainLanguage: "inherit"}}, {}}); err != nil {
		t.Fatal(err)
	}
	if got := served(); !got[eu] || got[ca] {
		t.Fatalf("served %v", got)
	}
	if err := record([]Market{{Domain: ca}}); err != nil {
		t.Fatal(err)
	}
	if got := served(); got[eu] || !got[ca] {
		t.Fatalf("served %v", got)
	}
}

// A read of an older snapshot cannot undo a newer save.
func TestReadPreservesCommittedMarketDomains(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	ctx := context.Background()
	suffix := store.String()[:8] + ".example.com"
	eu, ca := "eu-"+suffix, "ca-"+suffix
	if _, err := pool.Exec(ctx, `INSERT INTO domains(host,kind,serves_market)VALUES($1,'custom',false), ($2,'custom',false)`, eu, ca); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO store_markets(markets) VALUES(jsonb_build_array(jsonb_build_object('domain',$1::text))) ON CONFLICT(singleton) DO UPDATE SET markets=excluded.markets`, ca); err != nil {
		t.Fatal(err)
	}
	settings := markets.MarketSettings{Markets: []Market{{ID: "eu", Domain: eu}, {ID: "us"}}}
	if err := NewPolicy(markets.PolicyDeps{DB: pool}).Read(ctx, store, &settings); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	rows, err := pool.Query(ctx, `SELECT host, serves_market FROM domains WHERE true`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var h string
		var s bool
		_ = rows.Scan(&h, &s)
		got[h] = s
	}
	if got[eu] || !got[ca] {
		t.Fatalf("serves_market after read: %v", got)
	}
	if len(settings.AvailableDomains) != 2 {
		t.Fatalf("available domains %v", settings.AvailableDomains)
	}
}
