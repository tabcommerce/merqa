package domaincmd

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/modules/stores/initcmd"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/storeidentity"
)

const platform, custom, other = "shop.merqa.test", "www.brand.test", "brand.test"

func shop(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), `INSERT INTO domains(host,kind) VALUES($1,'platform')`, platform); err != nil {
		t.Fatal(err)
	}
	return db, id.String()
}

func run(t *testing.T, db *pgxpool.Pool, id string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := Run(t.Context(), db, id, args, &out)
	return strings.TrimSpace(out.String()), err
}

func want(t *testing.T, db *pgxpool.Pool, id, line string, args ...string) {
	t.Helper()
	if got, err := run(t, db, id, args...); err != nil || got != line {
		t.Fatalf("%v: %s, %v; want %s", args, got, err, line)
	}
}

func primary(t *testing.T, db *pgxpool.Pool) string {
	t.Helper()
	var host string
	if err := db.QueryRow(t.Context(), `SELECT host FROM domains WHERE is_primary`).Scan(&host); err != nil {
		t.Fatal(err)
	}
	return host
}

// Switching to a custom domain, repeating the command and switching back: each step is one JSON
// line, and a repeat reports no change.
func TestPrimaryDomainSwitchesAndResets(t *testing.T) {
	db, id := shop(t)
	want(t, db, id, `{"primary":"shop.merqa.test","changed":true}`, "add", custom)
	want(t, db, id, `{"primary":"shop.merqa.test","changed":false}`, "add", custom)
	want(t, db, id, `{"primary":"www.brand.test","changed":true}`, "set-primary", custom)
	want(t, db, id, `{"primary":"www.brand.test","changed":false}`, "set-primary", custom)
	want(t, db, id, `{"primary":"www.brand.test","domains":[{"host":"www.brand.test","kind":"custom","primary":true,"serves_market":false},{"host":"shop.merqa.test","kind":"platform","primary":false,"serves_market":false}]}`, "list")
	if got := primary(t, db); got != custom {
		t.Fatal(got)
	}
	want(t, db, id, `{"primary":"shop.merqa.test","changed":true}`, "reset-primary")
	want(t, db, id, `{"primary":"shop.merqa.test","changed":false}`, "reset-primary")
	// The platform domain can also be named.
	want(t, db, id, `{"primary":"www.brand.test","changed":true}`, "set-primary", custom)
	want(t, db, id, `{"primary":"shop.merqa.test","changed":true}`, "set-primary", platform)
	var events int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM audit_events WHERE action='store.primary_domain_changed' AND user_id IS NULL`).Scan(&events); err != nil || events != 4 {
		t.Fatal(events, err)
	}
}

// Every link the store generates reads the primary domain when it is built: the Admin's storefront
// links, review and feed links.
func TestLinksFollowThePrimaryDomain(t *testing.T) {
	db, id := shop(t)
	want(t, db, id, `{"primary":"shop.merqa.test","changed":true}`, "add", custom)
	origin, err := stores.ParseOrigin("http://{handle}.merqa.test:8081")
	if err != nil {
		t.Fatal(err)
	}
	service, q := stores.New(stores.Deps{DB: db, Origin: origin}), sqlc.New(db)
	check := func(url, host string) {
		t.Helper()
		if got, err := service.LiveStorefrontURL(t.Context(), uuid.MustParse(id)); err != nil || got != url {
			t.Errorf("storefront URL %q, %v; want %q", got, err, url)
		}
		if row, err := q.ReviewInvitationHost(t.Context()); err != nil || row.Host != host {
			t.Errorf("review host %q, %v", row.Host, err)
		}
		if row, err := q.GetFeedStore(t.Context()); err != nil || row.Host != host {
			t.Errorf("feed host %q, %v", row.Host, err)
		}
		if row, err := q.ReadSetup(t.Context()); err != nil || row.PrimaryDomain != host {
			t.Errorf("setup primary %q, %v", row.PrimaryDomain, err)
		}
	}
	check("http://shop.merqa.test:8081", platform)
	want(t, db, id, `{"primary":"www.brand.test","changed":true}`, "set-primary", custom)
	check("https://www.brand.test", custom)
	want(t, db, id, `{"primary":"shop.merqa.test","changed":true}`, "reset-primary")
	check("http://shop.merqa.test:8081", platform)
}

func TestPrimaryDomainRefusals(t *testing.T) {
	db, id := shop(t)
	want(t, db, id, `{"primary":"shop.merqa.test","changed":true}`, "add", custom)
	want(t, db, id, `{"primary":"shop.merqa.test","changed":true}`, "add", other)
	refused := func(target error, status int, args ...string) {
		t.Helper()
		out, err := run(t, db, id, args...)
		if !errors.Is(err, target) || out != "" || Status(err) != status {
			t.Errorf("%v: %q, %v (status %d); want %v (status %d)", args, out, err, Status(err), target, status)
		}
	}
	refused(stores.ErrDomainNotFound, StatusNotFound, "set-primary", "unknown.test")
	for _, args := range [][]string{nil, {"set-primary"}, {"set-primary", ""}, {"set-primary", "https://www.brand.test"}, {"set-primary", "WWW.brand.test"},
		{"set-primary", "10.0.0.1"}, {"reset-primary", custom}, {"promote", custom}, {"add", platform}, {"remove", platform}, {"list", "x"}} {
		refused(storeidentity.ErrArgument, 0, args...)
	}
	if _, err := run(t, db, uuid.NewString(), "set-primary", custom); !errors.Is(err, storeidentity.ErrIdentity) {
		t.Fatal(err)
	}
	if got := primary(t, db); got != platform {
		t.Fatal(got)
	}

	// The primary domain is removed only after another domain is primary: by the command and by
	// anything that writes the table.
	want(t, db, id, `{"primary":"www.brand.test","changed":true}`, "set-primary", custom)
	refused(stores.ErrPrimaryDomain, StatusPrimary, "remove", custom)
	var pg *pgconn.PgError
	if _, err := db.Exec(t.Context(), `DELETE FROM domains WHERE host=$1 AND kind='custom'`, custom); !errors.As(err, &pg) || pg.Code != "23001" || !strings.HasPrefix(pg.Message, "primary_domain: www.brand.test ") {
		t.Fatalf("direct delete: %v", err)
	}
	want(t, db, id, `{"primary":"www.brand.test","changed":true}`, "remove", other)
	want(t, db, id, `{"primary":"www.brand.test","changed":false}`, "remove", other)
	want(t, db, id, `{"primary":"shop.merqa.test","changed":true}`, "reset-primary")
	want(t, db, id, `{"primary":"shop.merqa.test","changed":true}`, "remove", custom)

	// A domain a market is served on keeps serving that market; it is not the store's primary.
	want(t, db, id, `{"primary":"shop.merqa.test","changed":true}`, "add", other)
	if _, err := db.Exec(t.Context(), `UPDATE domains SET serves_market=true WHERE host=$1`, other); err != nil {
		t.Fatal(err)
	}
	refused(stores.ErrDomainServesMarket, StatusServesMarket, "set-primary", other)
	if _, err := db.Exec(t.Context(), `UPDATE domains SET serves_market=false WHERE host=$1`, other); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO store_markets(markets) VALUES(jsonb_build_array(jsonb_build_object('domain',$1::text))) ON CONFLICT(singleton) DO UPDATE SET markets=excluded.markets`, other); err != nil {
		t.Fatal(err)
	}
	refused(stores.ErrDomainServesMarket, StatusServesMarket, "remove", other)
	refused(stores.ErrDomainServesMarket, StatusServesMarket, "set-primary", other)
	if got := primary(t, db); got != platform {
		t.Fatal(got)
	}
}

// Provisioning repeated after the owner chose a custom primary (a control plane re-running its
// `store init --name … --primary-domain <platform host>`) does not take the choice back.
func TestRepeatedProvisioningKeepsTheCustomPrimary(t *testing.T) {
	db, id := shop(t)
	want(t, db, id, `{"primary":"shop.merqa.test","changed":true}`, "add", custom)
	want(t, db, id, `{"primary":"www.brand.test","changed":true}`, "set-primary", custom)
	var out bytes.Buffer
	if err := initcmd.Run(t.Context(), db, id, []string{"--name", "Shop", "--primary-domain", platform}, &out); err != nil || out.String() != "{\"changed\":[\"name\"],\"unchanged\":[\"primary_domain\"]}\n" {
		t.Fatal(out.String(), err)
	}
	if got := primary(t, db); got != custom {
		t.Fatal(got)
	}
}

// Why `store init --primary-domain` is not the switch: it names the platform domain. With a host
// the store does not have, it renames the platform domain instead of refusing.
func TestInitPrimaryDomainRenamesThePlatformDomain(t *testing.T) {
	db, id := shop(t)
	var out bytes.Buffer
	if err := initcmd.Run(context.Background(), db, id, []string{"--primary-domain", "typo.brand.test"}, &out); err != nil {
		t.Fatal(err)
	}
	var hosts []string
	rows, err := db.Query(t.Context(), `SELECT host||':'||kind||':'||is_primary FROM domains ORDER BY host`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			t.Fatal(err)
		}
		hosts = append(hosts, h)
	}
	if got := strings.Join(hosts, " "); got != "typo.brand.test:platform:true" {
		t.Fatal(got)
	}
}
