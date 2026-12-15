package fxsync

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/fxrates"
	"tabcommerce.io/platform/pgtest"
)

// shop is a connected store whose markets document holds rows and fx.
func shop(t *testing.T, pool *pgxpool.Pool, verified bool, rows, fx string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	id := pgtest.Store(t, pool)
	if _, err := pool.Exec(ctx, `INSERT INTO store_markets(version,markets,fx) VALUES (4, $1, $2)`, rows, fx); err != nil {
		t.Fatal(err)
	}
	return id
}

type stored struct {
	version  int64
	rows     map[string]map[string]any // by market id
	fx       map[string]map[string]any
	revision int64 // the store's runtime revision
	due      bool
}

func read(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) stored {
	t.Helper()
	var out stored
	var rows, fx []byte
	if err := pool.QueryRow(context.Background(), `SELECT m.version, m.markets, m.fx, COALESCE(r.revision, 0), COALESCE(r.delivered_revision < r.revision AND r.due_at <= now(), false)
		FROM store_markets m LEFT JOIN store_runtime r ON true`).Scan(&out.version, &rows, &fx, &out.revision, &out.due); err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := json.Unmarshal(rows, &list); err != nil {
		t.Fatal(err)
	}
	out.rows = map[string]map[string]any{}
	for _, row := range list {
		out.rows[row["id"].(string)] = row
	}
	if err := json.Unmarshal(fx, &out.fx); err != nil {
		t.Fatal(err)
	}
	return out
}

// automatic is a stored row (every stored key) of a market on an automatic rate.
func automatic(id, currency, rate string) string {
	return `{"active":true,"commerce":{},"inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"inherit","shipping":"inherit"},"parent_id":"","domain":"","id":"` + id + `","name":"` + id +
		`","primary":false,"countries":[],"currency":"` + currency + `","currency_decimals":2,"rate":"` + rate + `","rate_mode":"automatic","price_adjustment_percent":0,"rounding":"x99","languages":["en_US"]}`
}

// CASE-FX-ON-PLATFORM: the FX sync reads the automatic markets from the
// platform's markets documents and writes rates and provenance there, with no
// Bridge call. A rate changes only from a fresh quote that is not older than
// the applied one and within 20% of the effective rate; anything else records
// its reason and keeps the rate. Manual markets and markets that inherit their
// currency are left alone. A changed rate advances the document version and
// the runtime revision, so the runtime sweep delivers it.
func TestFXSyncWritesThePlatformDocument(t *testing.T) {
	pool := pgtest.Pool(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	fetches, failing := 0, true
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches++
		if failing {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`[{"date":"2026-11-26","base":"USD","quote":"EUR","rate":0.8},{"date":"2026-11-26","base":"USD","quote":"GBP","rate":0.75},
			{"date":"2026-11-25","base":"USD","quote":"JPY","rate":150},{"date":"2026-11-10","base":"USD","quote":"CAD","rate":1.4},{"date":"2026-11-26","base":"USD","quote":"SEK","rate":10}]`))
	}))
	defer provider.Close()

	usd := `{"id":"us","name":"United States","primary":true,"active":true,"countries":["US"],"currency":"USD","rate":"1","rate_mode":"manual"}`
	main := shop(t, pool, true, `[`+usd+`,`+
		automatic("eu", "EUR", "0.92")+`,`+automatic("uk", "GBP", "0.5")+`,`+automatic("jp", "JPY", "149")+`,`+automatic("ca", "CAD", "1.36")+`,`+automatic("ch", "CHF", "0.88")+`,`+
		automatic("first", "EUR", "0.5")+`,`+automatic("moved", "GBP", "0.5")+`,`+automatic("se", "SEK", "10")+`,`+
		`{"id":"mx","name":"Mexico","primary":false,"currency":"MXN","rate":"17","rate_mode":"manual"},`+
		`{"id":"de","name":"Germany","primary":false,"currency":"EUR","rate":"0.92","rate_mode":"automatic","inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"inherit"}}]`,
		`{"eu":{"base":"USD","currency":"EUR","status":"current","error":"","provider":"frankfurter","date":"2026-11-25","checked_at":"2026-11-25T01:00:00+00:00","updated_at":"2026-11-20T01:00:00+00:00"},`+
			`"uk":{"base":"USD","currency":"GBP","status":"current","error":"","provider":"frankfurter","date":"2026-11-24","updated_at":"2026-11-24T01:00:00+00:00"},`+
			`"jp":{"base":"USD","currency":"JPY","status":"current","error":"","provider":"frankfurter","date":"2026-11-26","updated_at":"2026-11-26T01:00:00+00:00"},`+
			`"moved":{"base":"USD","currency":"EUR","status":"current","error":"","provider":"frankfurter","date":"2026-11-26","updated_at":"2026-11-26T01:00:00+00:00"},`+
			`"se":{"base":"USD","currency":"SEK","status":"current","error":"","provider":"frankfurter","date":"2026-11-25","updated_at":"2026-11-21T01:00:00+00:00"}}`)
	// A shop in another currency: the cross rate is quote/shop.
	euroDB := pgtest.FreshDB(t)
	euro := shop(t, euroDB, true, `[{"id":"eu","name":"Europe","primary":true,"currency":"EUR","rate":"1"},`+automatic("us", "USD", "1.2")+`]`, `{}`)
	// A rate that does not move: only the provenance changes.
	steadyDB := pgtest.FreshDB(t)
	steady := shop(t, steadyDB, true, `[`+usd+`,`+automatic("se", "SEK", "10")+`]`, `{"se":{"base":"USD","currency":"SEK","status":"current","error":"","provider":"frankfurter","date":"2026-11-25","updated_at":"2026-11-21T01:00:00+00:00"}}`)
	// Stores the sync leaves alone: no automatic market, and a Woo that does not answer.
	manualDB := pgtest.FreshDB(t)
	manual := shop(t, manualDB, true, `[`+usd+`,{"id":"mx","name":"Mexico","primary":false,"currency":"MXN","rate":"17","rate_mode":"manual"}]`, `{}`)
	goneDB := pgtest.FreshDB(t)
	gone := shop(t, goneDB, false, `[`+usd+`,`+automatic("eu", "EUR", "0.92")+`]`, `{}`)
	if _, err := goneDB.Exec(t.Context(), `INSERT INTO store_exit DEFAULT VALUES`); err != nil {
		t.Fatal(err)
	}

	s := &Service{Provider: &fxrates.Client{HTTP: provider.Client(), URL: provider.URL}, DB: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }}
	const stamp = "2026-11-26T12:00:00+00:00"

	// The provider is down: every automatic market records it and keeps its rate; nothing is delivered.
	s.Run(ctx)
	got := read(t, pool, main)
	if got.version != 4 || got.revision != 0 || got.rows["eu"]["rate"] != "0.92" || got.rows["first"]["rate"] != "0.5" {
		t.Fatalf("provider down: version %d revision %d rows %v", got.version, got.revision, got.rows)
	}
	for _, id := range []string{"eu", "uk", "jp", "ca", "ch", "first", "moved", "se"} {
		if state := got.fx[id]; state["status"] != "failed" || state["error"] != "provider_unavailable" || state["checked_at"] != stamp {
			t.Errorf("provider down, %s: %v", id, state)
		}
	}
	if got.fx["eu"]["date"] != "2026-11-25" || got.fx["eu"]["provider"] != "frankfurter" || got.fx["first"]["date"] != nil || got.fx["mx"] != nil || got.fx["de"] != nil {
		t.Errorf("provider down changed what was applied: %v", got.fx)
	}

	failing = false
	for _, otherDB := range []*pgxpool.Pool{euroDB, steadyDB, manualDB, goneDB} {
		other := Service{DB: otherDB, Logger: s.Logger, Provider: s.Provider, Now: s.Now}
		other.Run(ctx)
	}
	s.Run(ctx)
	got = read(t, pool, main)
	// Applied: a fresh quote, not older than the applied one, within 20%.
	if state := got.fx["eu"]; got.rows["eu"]["rate"] != "0.8" || state["status"] != "current" || state["error"] != "" || state["date"] != "2026-11-26" || state["provider"] != "frankfurter" ||
		state["updated_at"] != stamp || state["checked_at"] != stamp || state["base"] != "USD" || state["currency"] != "EUR" {
		t.Errorf("an applied quote: %v %v", got.rows["eu"]["rate"], state)
	}
	// The first observation of a market applies whatever the stored rate was; so does the first one in a new currency.
	for _, id := range []string{"first", "moved"} {
		want := map[string]string{"first": "0.8", "moved": "0.75"}[id]
		if state := got.fx[id]; got.rows[id]["rate"] != want || state["status"] != "current" || state["date"] != "2026-11-26" || state["updated_at"] != stamp {
			t.Errorf("a first observation, %s: %v %v", id, got.rows[id]["rate"], state)
		}
	}
	if got.fx["moved"]["currency"] != "GBP" {
		t.Errorf("the provenance of the old currency was kept: %v", got.fx["moved"])
	}
	// The same rate again: the quote's date moves, the time the rate last changed does not.
	if state := got.fx["se"]; got.rows["se"]["rate"] != "10" || state["status"] != "current" || state["date"] != "2026-11-26" || state["updated_at"] != "2026-11-21T01:00:00+00:00" {
		t.Errorf("an unchanged rate: %v", state)
	}
	// Refused: each records its reason and keeps the rate and what was applied before.
	for id, want := range map[string][3]string{
		"uk": {"0.5", "rate_jump", "2026-11-24"},   // 0.5 → 0.75 is a 50% move
		"jp": {"149", "older_quote", "2026-11-26"}, // the quote is from the day before the applied one
		"ca": {"1.36", "stale_quote", ""},          // the quote is sixteen days old
		"ch": {"0.88", "unsupported_currency", ""}, // the provider has no CHF
	} {
		state := got.fx[id]
		date, _ := state["date"].(string)
		if got.rows[id]["rate"] != want[0] || state["status"] != "failed" || state["error"] != want[1] || date != want[2] || state["checked_at"] != stamp {
			t.Errorf("a refused quote, %s: %v %v", id, got.rows[id]["rate"], state)
		}
	}
	// Left alone: the manual market, and the one that inherits its currency.
	if got.rows["mx"]["rate"] != "17" || got.fx["mx"] != nil || got.rows["de"]["rate"] != "0.92" || got.fx["de"] != nil || got.rows["us"]["rate"] != "1" || got.fx["us"] != nil {
		t.Errorf("markets outside the sync changed: %v %v", got.rows, got.fx)
	}
	// Nothing else of a row changes: it is the stored row key for key, with the new rate (Bridge
	// refuses a delivered row that lost a key or changed a type).
	var want map[string]any
	_ = json.Unmarshal([]byte(automatic("eu", "EUR", "0.8")), &want)
	if !reflect.DeepEqual(got.rows["eu"], want) || len(got.rows) != 11 {
		t.Errorf("a row changed beyond its rate:\n%v\nwant:\n%v", got.rows["eu"], want)
	}
	_ = json.Unmarshal([]byte(automatic("uk", "GBP", "0.5")), &want)
	if !reflect.DeepEqual(got.rows["uk"], want) {
		t.Errorf("a refused quote changed its row: %v", got.rows["uk"])
	}
	// Rates changed: the document and the runtime advance, and the runtime sweep will deliver.
	if got.version != 5 || got.revision != 1 || !got.due {
		t.Fatalf("after applying rates: version %d revision %d due %v", got.version, got.revision, got.due)
	}

	if got := read(t, euroDB, euro); got.rows["us"]["rate"] != "1.25" || got.fx["us"]["base"] != "EUR" || got.fx["us"]["currency"] != "USD" || got.fx["us"]["status"] != "current" || got.version != 5 || got.revision != 1 {
		t.Errorf("a shop in euros: %v %v version %d", got.rows["us"], got.fx["us"], got.version)
	}
	// Provenance alone is not a change to deliver, or one a merchant editing markets should conflict with.
	if got := read(t, steadyDB, steady); got.fx["se"]["date"] != "2026-11-26" || got.fx["se"]["checked_at"] != stamp || got.version != 4 || got.revision != 0 {
		t.Errorf("a rate that did not move: %v version %d revision %d", got.fx["se"], got.version, got.revision)
	}
	if got := read(t, manualDB, manual); len(got.fx) != 0 || got.version != 4 || got.revision != 0 {
		t.Errorf("a store without automatic markets: %v", got)
	}
	if got := read(t, goneDB, gone); len(got.fx) != 0 || got.rows["eu"]["rate"] != "0.92" || got.version != 4 {
		t.Errorf("a store whose Woo does not answer: %v", got)
	}

	// The day's snapshot is fetched once; a later sweep the same day applies it again and changes no rate.
	s.Run(ctx)
	if got := read(t, pool, main); fetches != 4 || got.version != 5 || got.revision != 1 || got.rows["eu"]["rate"] != "0.8" || got.fx["uk"]["error"] != "rate_jump" {
		t.Errorf("a second sweep: %d fetches, version %d revision %d", fetches, got.version, got.revision)
	}

	// A market save made while the sync was computing wins: a result for an older version is not written.
	before := read(t, pool, main)
	written, err := sqlc.New(pool).WriteMarketRates(ctx, sqlc.WriteMarketRatesParams{Version: before.version - 1, Markets: []byte(`[]`), Fx: []byte(`{}`), RatesChanged: true})
	if after := read(t, pool, main); err != nil || written || after.version != before.version || len(after.rows) != 11 || after.revision != before.revision {
		t.Errorf("a result for an older version was written: %v %v", written, err)
	}

	// A market's shipping policy is written by the shipping editor without moving the version
	// (shipping.md "Shipping source"): a result computed before such a change keeps the policy stored now.
	var computed []byte
	if err := steadyDB.QueryRow(ctx, `SELECT markets FROM store_markets`).Scan(&computed); err != nil {
		t.Fatal(err)
	}
	if _, err := steadyDB.Exec(ctx, `UPDATE store_markets SET markets = jsonb_set(markets, '{1,inheritance,shipping}', '"custom"')`); err != nil {
		t.Fatal(err)
	}
	written, err = sqlc.New(steadyDB).WriteMarketRates(ctx, sqlc.WriteMarketRatesParams{Version: 4, Markets: []byte(strings.Replace(string(computed), `"rate": "10"`, `"rate": "11"`, 1)), Fx: []byte(`{}`), RatesChanged: true})
	after := read(t, steadyDB, steady)
	if err != nil || !written || after.rows["se"]["rate"] != "11" || after.rows["se"]["inheritance"].(map[string]any)["shipping"] != "custom" || after.version != 5 || after.revision != 1 {
		t.Errorf("a result over a changed shipping policy: %v %v (%v)", after.rows["se"], after.version, err)
	}
}
