package stores

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/platform/storeidentity"
)

func TestHandle(t *testing.T) {
	for name, want := range map[string]string{
		"Atelier Demo":            "atelier-demo",
		"  Café & Co.  ":          "caf-co",
		"北京小店":                    "store",
		"---":                     "store",
		strings.Repeat("ab ", 20): "ab-ab-ab-ab-ab-ab-ab-ab-ab-ab",
	} {
		if got := Handle(name); got != want {
			t.Errorf("Handle(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestParseOrigin(t *testing.T) {
	o, err := ParseOrigin("http://{handle}.localhost:8081")
	if err != nil {
		t.Fatal(err)
	}
	if got := o.URL("demo.localhost"); got != "http://demo.localhost:8081" {
		t.Fatalf("URL = %q", got)
	}
	for _, bad := range []string{"http://localhost:8081", "http://shop-{handle}.example.com", "{handle}.example.com", "https://{handle}.example.com/x"} {
		if _, err := ParseOrigin(bad); err == nil {
			t.Errorf("ParseOrigin(%q) accepted", bad)
		}
	}
}

type fixture struct {
	svc    *Service
	pool   *pgxpool.Pool
	user   uuid.UUID
	admin  *sealedbox.PrivateKey
	themes []uuid.UUID
	suffix string
}

// newFixture is a stores service on PostgreSQL alone: it has no client for any site.
func newFixture(t *testing.T) *fixture {
	return fixtureWithPool(t, pgtest.Pool(t))
}
func fixtureWithPool(t *testing.T, pool *pgxpool.Pool) *fixture {
	ctx := context.Background()
	if err := storeidentity.Init(ctx, pool, uuid.New(), "Store"); err != nil {
		t.Fatal(err)
	}
	f := &fixture{pool: pool, suffix: "t" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10] + ".test"}
	var err error
	if f.admin, err = sealedbox.GenerateKey(); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, name, password_hash) VALUES ($1, 'Owner', 'x') RETURNING id`,
		"owner-"+uuid.NewString()+"@example.com").Scan(&f.user); err != nil {
		t.Fatal(err)
	}
	origin, err := ParseOrigin("http://{handle}." + f.suffix + ":8081")
	if err != nil {
		t.Fatal(err)
	}
	f.svc = New(Deps{
		DB: pool, AdminKey: f.admin, Origin: origin,
		InstallTheme: func(_ context.Context, id uuid.UUID) error { f.themes = append(f.themes, id); return nil },
	})
	return f
}

func TestCreateGivesOwnerHostAndTheme(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	store, err := f.svc.Create(ctx, f.user, " Atelier Demo ")
	if err != nil {
		t.Fatal(err)
	}
	if store.Name != "Atelier Demo" {
		t.Fatalf("store = %+v", store)
	}
	if len(store.Domains) != 1 || store.Domains[0].Host != "atelier-demo."+f.suffix || store.Domains[0].URL != "http://atelier-demo."+f.suffix+":8081" {
		t.Fatalf("domains = %+v", store.Domains)
	}
	if len(f.themes) != 1 || f.themes[0] != store.ID {
		t.Fatalf("theme installs = %v", f.themes)
	}

	list, err := f.svc.List(ctx, f.user)
	if err != nil || len(list) != 1 || list[0].Role != RoleOwner || list[0].StorefrontURL == "" {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func TestCreateUndoesTheStoreWhenTheThemeFails(t *testing.T) {
	f := newFixture(t)
	var before string
	if err := f.pool.QueryRow(t.Context(), `SELECT name FROM stores WHERE singleton`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	f.svc.deps.InstallTheme = func(context.Context, uuid.UUID) error { return errors.New("disk full") }
	if _, err := f.svc.Create(context.Background(), f.user, "Broken"); err == nil {
		t.Fatal("expected an error")
	}
	var after string
	if err := f.pool.QueryRow(t.Context(), `SELECT name FROM stores WHERE singleton`).Scan(&after); err != nil || after != before {
		t.Fatalf("preferences after failed setup: %q, want %q: %v", after, before, err)
	}
	if list, _ := f.svc.List(context.Background(), f.user); len(list) != 0 {
		t.Fatalf("half-made store left behind: %+v", list)
	}
}

func TestLiveStorefrontURL(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	store, err := f.svc.Create(ctx, f.user, "Live Check")
	if err != nil {
		t.Fatal(err)
	}
	// A new store serves at once (behind its password); a paused one has no live address.
	if got, err := f.svc.LiveStorefrontURL(ctx, store.ID); err != nil || got != store.Domains[0].URL {
		t.Fatalf("live store = %q, %v; want %q", got, err, store.Domains[0].URL)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE stores SET edge_paused = true WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.LiveStorefrontURL(ctx, store.ID); err != nil || got != "" {
		t.Fatalf("paused store = %q, %v", got, err)
	}
	if _, err := New(Deps{DB: pgtest.PristinePool(t)}).LiveStorefrontURL(ctx, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown store: %v", err)
	}
}

func assertSingleStoreRows(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	for _, table := range []string{"stores", "memberships", "domains"} {
		var n int
		if err := db.QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s rows=%d err=%v", table, n, err)
		}
	}
}
func TestSingleStoreRefusesSecond(t *testing.T) {
	f := fixtureWithPool(t, pgtest.IsolatedPool(t))
	ctx := context.Background()
	if _, err := f.svc.Create(ctx, f.user, "First"); err != nil {
		t.Fatal(err)
	}
	var other uuid.UUID
	if err := f.pool.QueryRow(ctx, "INSERT INTO users(email,name,password_hash)VALUES('other@example.test','Other','x') RETURNING id").Scan(&other); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []uuid.UUID{f.user, other} {
		if _, err := f.svc.Create(ctx, owner, "Second"); !errors.Is(err, ErrStoreLimit) {
			t.Fatalf("second: %v", err)
		}
	}
	assertSingleStoreRows(t, f.pool)
}
func TestConcurrentCreateKeepsOneStore(t *testing.T) {
	f := fixtureWithPool(t, pgtest.IsolatedPool(t))
	var wg sync.WaitGroup
	results := make(chan error, 10)
	start := make(chan struct{})
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := f.svc.Create(context.Background(), f.user, fmt.Sprintf("Store %d", i))
			results <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		} else if !errors.Is(err, ErrStoreLimit) {
			t.Fatal(err)
		}
	}
	if success != 1 {
		t.Fatalf("created %d", success)
	}
	assertSingleStoreRows(t, f.pool)
}

// Once a custom domain is the primary (custom-domains.md "Primary domain"), the store's storefront
// address everywhere in the Admin (store list, launch, recovery links) is that domain; the
// platform domain only redirects there.
func TestStorefrontURLsUsePrimaryDomain(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	store, err := f.svc.Create(ctx, f.user, "Primary Check")
	if err != nil {
		t.Fatal(err)
	}
	platform := store.Domains[0].URL
	custom := "www-" + store.ID.String()[:8] + ".customer.example"
	for _, q := range []string{
		`UPDATE stores SET edge_paused=false WHERE singleton`,
		`INSERT INTO domains(host,kind) VALUES('` + custom + `','custom')`,
	} {
		if _, err := f.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	urls := func() (list, live string) {
		rows, err := f.svc.List(ctx, f.user)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.ID == store.ID {
				list = r.StorefrontURL
			}
		}
		if live, err = f.svc.LiveStorefrontURL(ctx, store.ID); err != nil {
			t.Fatal(err)
		}
		return list, live
	}
	if list, live := urls(); list != platform || live != platform {
		t.Fatalf("platform primary: %q %q, want %q", list, live, platform)
	}
	for _, q := range []string{`UPDATE domains SET is_primary=false`, `UPDATE domains SET is_primary=true WHERE kind='custom'`} {
		if _, err := f.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	want := "https://" + custom
	if list, live := urls(); list != want || live != want {
		t.Fatalf("custom primary: %q %q, want %q", list, live, want)
	}
}
