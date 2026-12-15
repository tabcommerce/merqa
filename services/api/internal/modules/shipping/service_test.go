package shipping

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/runtime"
	"tabcommerce.io/platform/pgtest"
)

// marketRows is the store's markets document: Store default, Canada following
// it, and a sub-region with its own shipping.
const marketRows = `[` +
	`{"id":"us","name":"United States","primary":true,"active":true,"countries":["US"],"parent_id":"","inheritance":{"currency":"custom","catalogs":"custom","domain_language":"custom","shipping":"custom"},"currency":"USD","rate":"1"},` +
	`{"id":"ca","name":"Canada","primary":false,"active":true,"countries":["CA"],"parent_id":"","inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"inherit"},"currency":"USD","rate":"1","domain":"","languages":["en_US"]},` +
	`{"id":"west","name":"West Coast","primary":false,"active":true,"countries":["US:CA","US:OR"],"parent_id":"us","inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"custom"},"currency":"USD","rate":"1"}]`

// harness is a store in PostgreSQL and the shipping service over it. The store
// has no connection to any site: everything shipping reads is the store's own.
type harness struct {
	t     *testing.T
	ctx   context.Context
	db    *pgxpool.Pool
	store uuid.UUID
	actor audit.Actor
	// deliveries is the runtime module the service applies revisions with.
	deliveries *runtime.Service
	svc        *Service
}

// bareHarness is a store that never saved anything: no settings, no markets
// document, no locations.
func bareHarness(t *testing.T) *harness {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	deliveries := runtime.New(runtime.Deps{DB: db, Logger: logger})
	return &harness{t: t, ctx: context.Background(), db: db, store: store, actor: audit.Actor{StoreID: store}, deliveries: deliveries,
		svc: New(Deps{DB: db, Runtime: deliveries, Record: audit.New(audit.Deps{DB: db, Logger: logger}).Record, Logger: logger})}
}

// newHarness is a store that sells in USD from the United States and ships to
// the United States and Canada, with the markets of marketRows, an active
// location 3 and an inactive location 4.
func newHarness(t *testing.T) *harness {
	t.Helper()
	h := bareHarness(t)
	h.exec(`INSERT INTO commerce.store_settings ( currency, price_decimals, weight_unit, base_country, checkout_settings)
		VALUES ( 'USD', 2, 'kg', 'US', '{"general":{"ship_to":"specific","ship_countries":"[\"US\",\"CA\"]"}}')`)
	h.exec(`INSERT INTO store_markets ( markets) VALUES ( $1)`, marketRows)
	h.exec(`INSERT INTO commerce.stock_locations ( location_id, rank, country_code, active, fulfills_online)
		VALUES ( 3, 1, 'US', true, true), ( 4, 2, 'US', false, false)`)
	return h
}

func (h *harness) exec(sql string, args ...any) {
	h.t.Helper()
	if _, err := h.db.Exec(h.ctx, sql, args...); err != nil {
		h.t.Fatal(err)
	}
}

// markets is the store's markets document in Postgres: its version, and each
// market's shipping policy by id.
func (h *harness) markets() (version int64, policy map[string]string) {
	h.t.Helper()
	var raw []byte
	if err := h.db.QueryRow(h.ctx, `SELECT version, markets FROM store_markets WHERE true`).Scan(&version, &raw); err != nil {
		h.t.Fatal(err)
	}
	var rows []struct {
		ID          string `json:"id"`
		Inheritance struct {
			Currency string `json:"currency"`
			Shipping string `json:"shipping"`
		} `json:"inheritance"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		h.t.Fatal(err)
	}
	policy = map[string]string{}
	for _, r := range rows {
		policy[r.ID] = r.Inheritance.Currency + "/" + r.Inheritance.Shipping
	}
	return version, policy
}

// change applies an action that must succeed.
func (h *harness) change(action string, in Mutation) Snapshot {
	h.t.Helper()
	out, err := h.svc.Change(h.ctx, h.actor, action, in)
	if err != nil {
		h.t.Fatalf("%s %s: %v", action, in.Key, err)
	}
	return out
}

func (h *harness) get() Snapshot {
	h.t.Helper()
	out, err := h.svc.Get(h.ctx, h.store)
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

// runtime is the store's revision and the revision last applied, in Postgres.
func (h *harness) runtime() (revision, delivered int64) {
	h.t.Helper()
	err := h.db.QueryRow(h.ctx, `SELECT COALESCE(max(revision), 0), COALESCE(max(delivered_revision), 0) FROM store_runtime WHERE true`).Scan(&revision, &delivered)
	if err != nil {
		h.t.Fatal(err)
	}
	return revision, delivered
}

func (h *harness) audited(action, outcome string) int {
	h.t.Helper()
	var count int
	if err := h.db.QueryRow(h.ctx, `SELECT count(*) FROM audit_events WHERE action = $1 AND outcome = $2`, action, outcome).Scan(&count); err != nil {
		h.t.Fatal(err)
	}
	return count
}

func flag(v bool) *bool { return &v }

func key(n int) string { return fmt.Sprintf("shipping-intent-%04d", n) }

// standard is a save of a new flat option for the primary market: its price,
// and another price for one collection shipped from one location.
func standard(version string, n int) Mutation {
	return Mutation{Version: version, Key: key(n), MarketID: "us", Enabled: flag(true), Title: "Standard", FreeOver: "80", Rates: []Rate{
		{ID: "base", Type: "flat", Cost: "5", TransitTime: &Transit{Minimum: 3, Maximum: 5}, DeliveryDetails: "Signature required"},
		{ID: "big", Type: "flat", Cost: "9", Collections: []int64{7}, Locations: []int64{3}},
	}}
}

// ranged is a save of a new option priced by order amount: its ranges, and
// other ranges for one collection.
func ranged(version string, n int) Mutation {
	return Mutation{Version: version, Key: key(n), MarketID: "us", Enabled: flag(true), Title: "By order amount", Rates: []Rate{
		{ID: "all", Type: "amount", Bands: []Band{{Minimum: "0", Maximum: "10", Cost: "4"}, {Minimum: "10", Cost: "9"}}},
		{ID: "bulky", Type: "amount", Bands: []Band{{Minimum: "0", Cost: "12"}}, Collections: []int64{7}},
	}}
}

// express is a save of a second, simpler option.
func express(version string, n int) Mutation {
	return Mutation{Version: version, Key: key(n), MarketID: "us", Enabled: flag(true), Title: "Express", Rates: []Rate{{ID: "fast", Type: "flat", Cost: "15"}}}
}

func in(snapshot Snapshot, market string) []Option {
	out := []Option{}
	for _, o := range snapshot.Options {
		if o.MarketID == market {
			out = append(out, o)
		}
	}
	return out
}

func titles(options []Option) string {
	out := []string{}
	for _, o := range options {
		out = append(out, o.Title)
	}
	return strings.Join(out, ",")
}

func sameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// CASE-OPTIONS-STORED: options live in Postgres. The engine assigns their
// ids (never reused), their order within the market and their active state;
// the snapshot joins them with the store's facts.
func TestOptionsAreStoredOnThePlatform(t *testing.T) {
	h := newHarness(t)
	empty := h.get()
	if empty.Version != "0" || empty.Pending || empty.Options == nil || len(empty.Options) != 0 {
		t.Fatalf("a store without options: %+v", empty)
	}
	if empty.Currency != "USD" || empty.Decimals != 2 || empty.WeightUnit != "kg" || empty.BaseCountry != "US" || !slices.Equal(empty.ShippingCountries, []string{"US", "CA"}) {
		t.Errorf("store facts: %s %d %s %s %v", empty.Currency, empty.Decimals, empty.WeightUnit, empty.BaseCountry, empty.ShippingCountries)
	}
	if m := empty.Markets; len(m) != 3 || !m[0].Primary || m[0].StorefrontID != "us" || m[1].Shipping != "inherit" || m[1].SourceID != "us" || m[1].StorefrontID != "us" ||
		m[2].Countries[0] != "US:CA" || m[2].ParentID != "us" || m[2].Shipping != "custom" || m[2].SourceID != "west" || m[2].StorefrontID != "us" {
		t.Errorf("markets: %+v", empty.Markets)
	}
	if l := empty.Locations; len(l) != 2 || !l[0].Active || !l[0].FulfillsOnline || l[0].ID != 3 || l[0].CountryCode != "US" || l[1].Active {
		t.Errorf("locations: %+v", empty.Locations)
	}

	first := h.change(ActionSaveOption, standard("0", 1))
	if first.Version != "1" || len(first.Options) != 1 {
		t.Fatalf("first save: %+v", first)
	}
	saved := first.Options[0]
	if saved.ID < 1 || saved.MarketID != "us" || !saved.Enabled || saved.Title != "Standard" || saved.FreeOver != "80" || len(saved.Rates) != 2 {
		t.Fatalf("saved option: %+v", saved)
	}
	if r := saved.Rates[0]; r.ID != "base" || r.Type != "flat" || r.Cost != "5" || r.Bands == nil || len(r.Bands) != 0 || r.TransitTime == nil || *r.TransitTime != (Transit{3, 5}) ||
		r.DeliveryDetails != "Signature required" || r.Collections == nil || r.Locations == nil {
		t.Errorf("flat rate: %+v", r)
	}
	if r := saved.Rates[1]; r.ID != "big" || r.Type != "flat" || r.Cost != "9" || len(r.Bands) != 0 || r.TransitTime != nil || r.DeliveryDetails != "" ||
		!slices.Equal(r.Collections, []int64{7}) || !slices.Equal(r.Locations, []int64{3}) {
		t.Errorf("the price for a collection and a location: %+v", r)
	}

	second := h.change(ActionSaveOption, express("1", 2))
	local := ranged("2", 3)
	local.MarketID, local.Title = "west", "Local"
	third := h.change(ActionSaveOption, local)
	if third.Version != "3" || titles(third.Options) != "Standard,Express,Local" || third.Options[2].MarketID != "west" {
		t.Fatalf("options are ordered by market, then in the order they were added: %+v", third.Options)
	}
	if r := third.Options[2].Rates; len(r) != 2 || r[0].Type != "amount" || r[0].Cost != "" || len(r[0].Bands) != 2 || r[0].Bands[1] != (Band{Minimum: "10", Cost: "9"}) ||
		len(r[0].Collections) != 0 || r[1].Type != "amount" || r[1].Bands[0] != (Band{Minimum: "0", Cost: "12"}) || !slices.Equal(r[1].Collections, []int64{7}) {
		t.Errorf("order amount rates: %+v", r)
	}
	standardID, expressID, localID := saved.ID, second.Options[1].ID, third.Options[2].ID
	if expressID <= standardID || localID <= expressID {
		t.Fatalf("ids: %d %d %d", standardID, expressID, localID)
	}

	// An update keeps the option's id and place; "Set as inactive" keeps it.
	edit := standard("3", 4)
	edit.ID, edit.Title, edit.Enabled, edit.FreeOver = standardID, "Economy", flag(false), ""
	edit.Rates = edit.Rates[:1]
	edited := h.change(ActionSaveOption, edit)
	if o := edited.Options[0]; edited.Version != "4" || len(edited.Options) != 3 || o.ID != standardID || o.Title != "Economy" || o.Enabled || o.FreeOver != "" || len(o.Rates) != 1 {
		t.Fatalf("edited option: %+v", edited.Options)
	}

	reordered := h.change(ActionReorderOptions, Mutation{Version: "4", Key: key(5), MarketID: "us", IDs: []int64{expressID, standardID}})
	if reordered.Version != "5" || titles(reordered.Options) != "Express,Economy,Local" {
		t.Fatalf("reordered: %+v", reordered.Options)
	}

	deleted := h.change(ActionDeleteOption, Mutation{Version: "5", Key: key(6), MarketID: "us", ID: expressID})
	if deleted.Version != "6" || titles(deleted.Options) != "Economy,Local" {
		t.Fatalf("deleted: %+v", deleted.Options)
	}
	again := h.change(ActionSaveOption, express("6", 7))
	if titles(again.Options) != "Economy,Express,Local" || again.Options[1].ID <= localID {
		t.Fatalf("a new option goes to the end of its market with an id never used before: %+v", again.Options)
	}

	var stored string
	if err := h.db.QueryRow(h.ctx, `SELECT string_agg(market_id || ':' || title, ',' ORDER BY market_id, position) FROM shipping_options WHERE true`).Scan(&stored); err != nil || stored != "us:Economy,us:Express,west:Local" {
		t.Errorf("Postgres holds %q (%v)", stored, err)
	}
	if revision, delivered := h.runtime(); revision != 7 || delivered != 7 {
		t.Errorf("every change adds one to the revision and applies it: revision=%d applied=%d", revision, delivered)
	}
	if h.audited("shipping.save_option", "succeeded") != 5 || h.audited("shipping.reorder_options", "succeeded") != 1 || h.audited("shipping.delete_option", "succeeded") != 1 {
		t.Errorf("changes are audited")
	}

	// Options belong to their store.
	other := newHarness(t)
	if got := other.get(); got.Version != "0" || len(got.Options) != 0 {
		t.Errorf("another store sees these options: %+v", got)
	}
	if got := h.get(); got.Version != "7" || len(got.Options) != 3 {
		t.Errorf("snapshot: %+v", got)
	}
}

// What an option refers to is checked against the store: its market, the
// market's shipping policy, the store's price decimals, its active locations
// and the options already stored. A refused change leaves everything as it was.
func TestShippingReferencesAreChecked(t *testing.T) {
	h := newHarness(t)
	first := h.change(ActionSaveOption, standard("0", 1))
	id := first.Options[0].ID
	local := express("1", 2)
	local.MarketID = "west"
	westID := h.change(ActionSaveOption, local).Options[1].ID

	with := func(change func(*Mutation)) Mutation {
		m := standard("2", 3)
		change(&m)
		return m
	}
	amounts := func(change func(*Mutation)) Mutation {
		m := ranged("2", 3)
		change(&m)
		return m
	}
	weight := Rate{ID: "w", Type: "weight", Bands: []Band{{Minimum: "0", Maximum: "0.125", Cost: "4"}, {Minimum: "0.125", Cost: "6.50"}}}
	// A weight option may hold several prices too: this one is for what ships from location 3.
	austin := Rate{ID: "w-austin", Type: "weight", Bands: []Band{{Minimum: "0", Cost: "3"}}, Locations: []int64{3}}
	for name, tc := range map[string]struct {
		action string
		in     Mutation
		want   func(error) bool
	}{
		"unknown market":              {ActionSaveOption, with(func(m *Mutation) { m.MarketID = "mars" }), func(err error) bool { return errors.Is(err, ErrMarketNotFound) }},
		"market follows its parent":   {ActionSaveOption, with(func(m *Mutation) { m.MarketID = "ca" }), refused},
		"delete in a following one":   {ActionDeleteOption, Mutation{Version: "2", Key: key(3), MarketID: "ca", ID: id}, refused},
		"inactive location":           {ActionSaveOption, with(func(m *Mutation) { m.Rates[1].Locations = []int64{3, 4} }), invalidAt("rates[1].locations[1]")},
		"unknown location":            {ActionSaveOption, with(func(m *Mutation) { m.Rates[0].Locations = []int64{99} }), invalidAt("rates[0].locations[0]")},
		"free threshold decimals":     {ActionSaveOption, with(func(m *Mutation) { m.FreeOver = "80.125" }), invalidAt("free_over")},
		"price decimals":              {ActionSaveOption, with(func(m *Mutation) { m.Rates[0].Cost = "5.001" }), invalidAt("rates[0].cost")},
		"range price decimals":        {ActionSaveOption, amounts(func(m *Mutation) { m.Rates[1].Bands[0].Cost = "12.999" }), invalidAt("rates[1].bands[0].cost")},
		"order amount decimals":       {ActionSaveOption, amounts(func(m *Mutation) { m.Rates[0].Bands[0].Maximum = "10.005"; m.Rates[0].Bands[1].Minimum = "10.005" }), invalidAt("rates[0].bands[0]")},
		"update of an unknown option": {ActionSaveOption, with(func(m *Mutation) { m.ID = 999999999 }), func(err error) bool { return errors.Is(err, ErrOptionNotFound) }},
		"update in another market":    {ActionSaveOption, with(func(m *Mutation) { m.ID = westID }), func(err error) bool { return errors.Is(err, ErrOptionNotFound) }},
		"delete of an unknown option": {ActionDeleteOption, Mutation{Version: "2", Key: key(3), MarketID: "us", ID: 999999999}, func(err error) bool { return errors.Is(err, ErrOptionNotFound) }},
		"delete in another market":    {ActionDeleteOption, Mutation{Version: "2", Key: key(3), MarketID: "west", ID: id}, func(err error) bool { return errors.Is(err, ErrOptionNotFound) }},
		"reorder with a foreign id":   {ActionReorderOptions, Mutation{Version: "2", Key: key(3), MarketID: "us", IDs: []int64{id, westID}}, invalidAt("ids")},
		"reorder of another market":   {ActionReorderOptions, Mutation{Version: "2", Key: key(3), MarketID: "us", IDs: []int64{westID}}, invalidAt("ids")},
		"policy of an unknown market": {ActionSetPolicy, Mutation{Version: "2", Key: key(3), MarketID: "mars", Mode: "custom"}, func(err error) bool { return errors.Is(err, ErrMarketNotFound) }},
	} {
		if _, err := h.svc.Change(h.ctx, h.actor, tc.action, tc.in); !tc.want(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := h.get(); got.Version != "2" || len(got.Options) != 2 {
		t.Fatalf("a refused change changed something: %+v", got)
	}
	if revision, delivered := h.runtime(); revision != 2 || delivered != 2 {
		t.Fatalf("a refused change moved the runtime: revision=%d applied=%d", revision, delivered)
	}
	if h.audited("shipping.save_option", "failed") != 10 {
		t.Errorf("refused changes are audited")
	}

	// Weight ranges are in the store's weight unit, not money.
	heavy := Mutation{Version: "2", Key: key(4), MarketID: "us", Enabled: flag(true), Title: "By weight", Rates: []Rate{weight, austin}}
	if o := h.change(ActionSaveOption, heavy).Options[1]; o.Title != "By weight" || len(o.Rates) != 2 || !slices.Equal(o.Rates[1].Locations, []int64{3}) {
		t.Errorf("a weight option with two prices: %+v", o)
	}

	// A location the option already names may stay after it stops being active
	// (it simply ships nothing); naming it anew is refused.
	h.exec(`UPDATE commerce.stock_locations SET active = false WHERE location_id = 3`)
	keep := standard("3", 5)
	keep.ID, keep.Title = id, "Kept"
	if got := h.change(ActionSaveOption, keep); got.Options[0].Title != "Kept" || !slices.Equal(got.Options[0].Rates[1].Locations, []int64{3}) {
		t.Errorf("kept location: %+v", got.Options[0])
	}
	if _, err := h.svc.Change(h.ctx, h.actor, ActionSaveOption, standard("4", 6)); !invalidAt("rates[1].locations[0]")(err) {
		t.Errorf("a new option names an inactive location: %v", err)
	}

	// A store holds at most 200 options, copies included.
	h.exec(`INSERT INTO shipping_options (market_id, position, enabled, title, rates)
		SELECT 'us', 100 + n, true, 'Filler', '[]' FROM generate_series(1, 197) n`)
	if _, err := h.svc.Change(h.ctx, h.actor, ActionSaveOption, express("4", 7)); !invalidAt("market_id")(err) {
		t.Errorf("option 201: %v", err)
	}
	if _, err := h.svc.Change(h.ctx, h.actor, ActionSetPolicy, Mutation{Version: "4", Key: key(8), MarketID: "ca", Mode: "custom"}); !invalidAt("market_id")(err) {
		t.Errorf("copies beyond 200: %v", err)
	}
	if got := h.get(); got.Version != "4" || len(got.Options) != 200 {
		t.Errorf("the limit let something through: %s %d", got.Version, len(got.Options))
	}
}

func refused(err error) bool {
	var r *RefusedError
	return errors.As(err, &r) && r.Message != ""
}

func invalidAt(field string) func(error) bool {
	return func(err error) bool {
		var bad *InvalidError
		return errors.As(err, &bad) && bad.Field == field && bad.Message != ""
	}
}

// CASE-STALE-REFUSED: a change made on an older version is a conflict and
// changes nothing, also when two changes race on the same version.
func TestStaleVersionIsRefused(t *testing.T) {
	h := newHarness(t)
	first := h.change(ActionSaveOption, standard("0", 1))
	id := first.Options[0].ID

	late := standard("0", 2)
	late.Title = "Late"
	edit := standard("0", 3)
	edit.ID, edit.Title = id, "Edited late"
	for name, tc := range map[string]struct {
		action string
		in     Mutation
	}{
		"create":           {ActionSaveOption, late},
		"update":           {ActionSaveOption, edit},
		"delete":           {ActionDeleteOption, Mutation{Version: "0", Key: key(4), MarketID: "us", ID: id}},
		"reorder":          {ActionReorderOptions, Mutation{Version: "0", Key: key(5), MarketID: "us", IDs: []int64{id}}},
		"policy":           {ActionSetPolicy, Mutation{Version: "0", Key: key(6), MarketID: "ca", Mode: "custom"}},
		"a newer version":  {ActionSaveOption, express("2", 7)},
		"not a version":    {ActionSaveOption, express("v1", 8)},
		"negative version": {ActionSaveOption, express("-1", 9)},
	} {
		if _, err := h.svc.Change(h.ctx, h.actor, tc.action, tc.in); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: %v", name, err)
		}
	}
	got := h.get()
	if revision, _ := h.runtime(); revision != 1 || got.Version != "1" || titles(got.Options) != "Standard" || len(in(got, "ca")) != 0 {
		t.Fatalf("a stale change was applied: %+v", got)
	}
	if _, policy := h.markets(); policy["ca"] != "inherit/inherit" {
		t.Errorf("a stale policy was written: %v", policy)
	}

	// Two changes made on the same version: one wins, the other is a conflict.
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = h.svc.Change(h.ctx, h.actor, ActionSaveOption, express("1", 10+i))
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
		} else if !errors.Is(err, ErrConflict) {
			t.Errorf("racing change: %v", err)
		}
	}
	if got := h.get(); won != 1 || got.Version != "2" || titles(got.Options) != "Standard,Express" {
		t.Fatalf("%d racing changes won: %+v", won, got.Options)
	}
}

// CASE-RETRY-SAME: repeating the last applied request (same key, same body)
// answers the current snapshot and applies nothing; the key with another body
// is refused; only the last request is remembered.
func TestRepeatedIntentAppliesOnce(t *testing.T) {
	h := newHarness(t)
	request := standard("0", 1)
	first := h.change(ActionSaveOption, request)

	again := h.change(ActionSaveOption, standard("0", 1))
	if again.Version != "1" || len(again.Options) != 1 || again.Options[0].ID != first.Options[0].ID {
		t.Fatalf("the repeated request was applied again: %+v", again)
	}
	if revision, delivered := h.runtime(); revision != 1 || delivered != 1 {
		t.Errorf("the repeated request changed the runtime: revision=%d applied=%d", revision, delivered)
	}

	other := standard("0", 1)
	other.Title = "Something else"
	if _, err := h.svc.Change(h.ctx, h.actor, ActionSaveOption, other); !errors.Is(err, ErrIdempotency) {
		t.Errorf("the key with another body: %v", err)
	}
	if _, err := h.svc.Change(h.ctx, h.actor, ActionDeleteOption, Mutation{Version: "1", Key: key(1), MarketID: "us", ID: first.Options[0].ID}); !errors.Is(err, ErrIdempotency) {
		t.Errorf("the key with another action: %v", err)
	}
	if got := h.get(); got.Version != "1" || titles(got.Options) != "Standard" {
		t.Fatalf("a refused repeat changed the options: %+v", got)
	}

	// Only the last applied request is remembered: after another change the
	// first one is a stale write like any other.
	h.change(ActionSaveOption, express("1", 2))
	if _, err := h.svc.Change(h.ctx, h.actor, ActionSaveOption, request); !errors.Is(err, ErrConflict) {
		t.Errorf("an older request: %v", err)
	}
	if got := h.change(ActionSaveOption, express("1", 2)); got.Version != "2" || titles(got.Options) != "Standard,Express" {
		t.Fatalf("after the retries: %+v", got)
	}
}

// CASE-DELIVERED: a save stores the option in the form the Storefront reads
// and applies the new runtime revision: the snapshot is not pending, and the
// storefront market directory of that revision is derived from the store's
// markets document.
func TestSaveAppliesTheRuntime(t *testing.T) {
	h := newHarness(t)
	first := h.change(ActionSaveOption, standard("0", 1))
	if revision, delivered := h.runtime(); first.Pending || first.Version != "1" || revision != 1 || delivered != 1 {
		t.Fatalf("a save: pending=%v revision=%d applied=%d", first.Pending, revision, delivered)
	}
	// The stored rates are the form the Storefront reads: every key present, lists never null.
	var rates []byte
	if err := h.db.QueryRow(h.ctx, `SELECT rates FROM shipping_options WHERE id = $1`, first.Options[0].ID).Scan(&rates); err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"base","type":"flat","cost":"5","bands":[],"transit_time":{"minimum":3,"maximum":5},"delivery_details":"Signature required","collections":[],"locations":[]},` +
		`{"id":"big","type":"flat","cost":"9","bands":[],"transit_time":null,"delivery_details":"","collections":[7],"locations":[3]}]`
	if !sameJSON(rates, []byte(want)) {
		t.Errorf("stored rates:\n%s\nwant:\n%s", rates, want)
	}
	dir, err := h.deliveries.Directory(h.ctx, h.store)
	if err != nil || len(dir.Markets) != 1 || dir.Markets[0].ID != "us" {
		t.Errorf("the directory of the applied revision: %+v (%v)", dir, err)
	}

	local := ranged("1", 2)
	local.MarketID, local.Title = "west", "Local"
	second := h.change(ActionSaveOption, local)
	wantRates := `[{"id":"all","type":"amount","cost":"","bands":[{"minimum":"0","maximum":"10","cost":"4"},{"minimum":"10","maximum":"","cost":"9"}],"transit_time":null,"delivery_details":"","collections":[],"locations":[]},` +
		`{"id":"bulky","type":"amount","cost":"","bands":[{"minimum":"0","maximum":"","cost":"12"}],"transit_time":null,"delivery_details":"","collections":[7],"locations":[]}]`
	if err := h.db.QueryRow(h.ctx, `SELECT rates FROM shipping_options WHERE id = $1`, second.Options[1].ID).Scan(&rates); err != nil || !sameJSON(rates, []byte(wantRates)) {
		t.Errorf("stored order amount rates:\n%s\nwant:\n%s (%v)", rates, wantRates, err)
	}

	// A revision advanced elsewhere without being applied (the FX sync) leaves the store pending: reading
	// shipping applies it.
	h.exec(`UPDATE store_runtime SET revision = revision + 1 WHERE true`)
	if revision, delivered := h.runtime(); revision != 3 || delivered != 2 {
		t.Fatalf("a revision advanced elsewhere: revision=%d applied=%d", revision, delivered)
	}
	got := h.get()
	if revision, delivered := h.runtime(); got.Pending || got.Version != "3" || len(got.Options) != 2 || revision != 3 || delivered != 3 {
		t.Fatalf("after the read: %+v revision=%d applied=%d", got, revision, delivered)
	}
	// So does a change made on it.
	h.exec(`UPDATE store_runtime SET revision = revision + 1 WHERE true`)
	third := h.change(ActionSaveOption, express("4", 3))
	if revision, delivered := h.runtime(); third.Pending || third.Version != "5" || revision != 5 || delivered != 5 {
		t.Fatalf("a change over a pending revision: %+v revision=%d applied=%d", third, revision, delivered)
	}

	// A store that never saved anything has no runtime and is never pending; reading creates none.
	fresh := newHarness(t)
	if got := fresh.get(); got.Pending || got.Version != "0" {
		t.Errorf("a store without a runtime: %+v", got)
	}
	if revision, _ := fresh.runtime(); revision != 0 {
		t.Errorf("reading created a runtime at revision %d", revision)
	}

	// A store without a markets document has Store default alone, named after the country of its address.
	fresh.exec(`DELETE FROM store_markets WHERE true`)
	only := fresh.change(ActionSaveOption, express("0", 1))
	if m := only.Markets; len(m) != 1 || !m[0].Primary || m[0].ID != "us" || m[0].Name != "United States" || !slices.Equal(m[0].Countries, []string{"US"}) || m[0].Shipping != "custom" || m[0].SourceID != "us" || m[0].StorefrontID != "us" {
		t.Fatalf("a store without a markets document: %+v", only.Markets)
	}
	if revision, delivered := fresh.runtime(); only.Pending || len(only.Options) != 1 || revision != 1 || delivered != 1 {
		t.Fatalf("a save without a markets document: %+v revision=%d applied=%d", only, revision, delivered)
	}
}

// The snapshot is pending exactly while the store's revision is ahead of the one last applied.
func TestSnapshotIsPendingUntilTheRevisionIsApplied(t *testing.T) {
	for _, tc := range []struct {
		revision, delivered int64
		pending             bool
	}{{0, 0, false}, {2, 1, true}, {2, 2, false}} {
		if got := snapshot(facts{}, state{revision: tc.revision, delivered: tc.delivered}, Pickup{}); got.Pending != tc.pending || got.Version != fmt.Sprint(tc.revision) {
			t.Errorf("revision %d applied %d: %+v", tc.revision, tc.delivered, got)
		}
	}
}

// CASE-POLICY-ON-PLATFORM: a market starting to customize gets copies of its
// source's options when it has none of its own, and its shipping policy is
// written in the store's markets document in the same transaction. Following
// again keeps its options, unquoted; Store default always has its own shipping.
func TestCustomizeCopiesTheSourceOptions(t *testing.T) {
	h := newHarness(t)
	h.change(ActionSaveOption, standard("0", 1))
	quiet := express("1", 2)
	quiet.Enabled = flag(false)
	h.change(ActionSaveOption, quiet)
	local := express("2", 3)
	local.MarketID, local.Title = "west", "Local"
	before := h.change(ActionSaveOption, local)
	if version, policy := h.markets(); version != 1 || policy["ca"] != "inherit/inherit" {
		t.Fatalf("option changes moved the markets document: %d %v", version, policy)
	}

	custom := h.change(ActionSetPolicy, Mutation{Version: "3", Key: key(4), MarketID: "ca", Mode: "custom"})
	source, copies := in(custom, "us"), in(custom, "ca")
	if custom.Version != "4" || len(custom.Options) != 5 || !reflect.DeepEqual(source, in(before, "us")) || titles(in(custom, "west")) != "Local" {
		t.Fatalf("customizing changed other markets: %+v", custom.Options)
	}
	if len(copies) != 2 || titles(copies) != "Standard,Express" || !copies[0].Enabled || copies[1].Enabled {
		t.Fatalf("copies: %+v", copies)
	}
	for i, c := range copies {
		if c.ID <= before.Options[2].ID || c.FreeOver != source[i].FreeOver || !reflect.DeepEqual(c.Rates, source[i].Rates) {
			t.Errorf("copy %d: %+v", i, c)
		}
	}
	// The policy is the document's: only that market's shipping group changed.
	// The document's version did not: it is the market form's, and Customize
	// must not make an open form stale.
	if version, policy := h.markets(); version != 1 || policy["ca"] != "inherit/custom" || policy["us"] != "custom/custom" || policy["west"] != "inherit/custom" {
		t.Fatalf("the markets document after customizing: %d %v", version, policy)
	}
	// The stored rows are the ones the store had key for key, but for that one policy.
	var document []byte
	if err := h.db.QueryRow(h.ctx, `SELECT markets FROM store_markets WHERE true`).Scan(&document); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(marketRows, `"id":"ca","name":"Canada","primary":false,"active":true,"countries":["CA"],"parent_id":"","inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"inherit"}`,
		`"id":"ca","name":"Canada","primary":false,"active":true,"countries":["CA"],"parent_id":"","inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"custom"}`, 1)
	if want == marketRows || !sameJSON(document, []byte(want)) {
		t.Errorf("stored rows:\n%s\nwant:\n%s", document, want)
	}
	if m := custom.Markets[1]; m.ID != "ca" || m.Shipping != "custom" || m.SourceID != "ca" {
		t.Errorf("the snapshot shows the old policy: %+v", m)
	}
	// The copies and the policy are one revision, applied together.
	if revision, delivered := h.runtime(); revision != 4 || delivered != 4 || custom.Pending {
		t.Errorf("the copies were not applied: revision=%d applied=%d", revision, delivered)
	}

	// The market now has its own list.
	own := express("4", 5)
	own.MarketID, own.Title = "ca", "Canada Post"
	h.change(ActionSaveOption, own)

	// Following again keeps its options, dormant.
	follow := h.change(ActionSetPolicy, Mutation{Version: "5", Key: key(6), MarketID: "ca", Mode: "inherit"})
	if follow.Version != "6" || titles(in(follow, "ca")) != "Standard,Express,Canada Post" || follow.Markets[1].Shipping != "inherit" || follow.Markets[1].SourceID != "us" {
		t.Fatalf("following: %+v %+v", follow.Markets[1], in(follow, "ca"))
	}
	if version, policy := h.markets(); version != 1 || policy["ca"] != "inherit/inherit" {
		t.Fatalf("the markets document after following: %d %v", version, policy)
	}
	// Customizing again copies nothing: it has options of its own.
	back := h.change(ActionSetPolicy, Mutation{Version: "6", Key: key(7), MarketID: "ca", Mode: "custom"})
	if back.Version != "7" || titles(in(back, "ca")) != "Standard,Express,Canada Post" || len(in(back, "us")) != 2 || back.Markets[1].Shipping != "custom" {
		t.Fatalf("customizing again: %+v", back.Options)
	}
	// The same request again changes nothing more.
	if again := h.change(ActionSetPolicy, Mutation{Version: "6", Key: key(7), MarketID: "ca", Mode: "custom"}); again.Version != "7" {
		t.Errorf("a repeated policy was applied again: %s", again.Version)
	}
	// The shipping policy is the shipping editor's: it never moves the version an
	// open market form saves under. The runtime revision is what orders it.
	if version, policy := h.markets(); version != 1 || policy["ca"] != "inherit/custom" {
		t.Errorf("the markets document after three policy changes: %d %v", version, policy)
	}
	if revision, delivered := h.runtime(); revision != 7 || delivered != 7 {
		t.Errorf("the runtime after three policy changes: revision=%d applied=%d", revision, delivered)
	}

	// Store default always has its own shipping.
	for _, mode := range []string{"inherit", "custom"} {
		if _, err := h.svc.Change(h.ctx, h.actor, ActionSetPolicy, Mutation{Version: "7", Key: key(8), MarketID: "us", Mode: mode}); !refused(err) {
			t.Errorf("Store default %s: %v", mode, err)
		}
	}
	if version, policy := h.markets(); version != 1 || policy["us"] != "custom/custom" {
		t.Errorf("a refused policy was written: %d %v", version, policy)
	}
	if revision, _ := h.runtime(); revision != 7 {
		t.Errorf("a refused policy moved the runtime to %d", revision)
	}

	// The copies and the policy are one transaction under the runtime revision:
	// when a markets save lands while the policy is being checked (it advances
	// the runtime too), neither is written. The pickup reader runs between the
	// read of the store's state and the write, so it is where the save lands.
	racing := newHarness(t)
	racing.change(ActionSaveOption, standard("0", 1))
	racing.svc.deps.Pickup = func(context.Context, uuid.UUID) (Pickup, error) {
		racing.exec(`WITH saved AS (UPDATE store_markets SET version = version + 1 WHERE true)
			UPDATE store_runtime SET revision = revision + 1 WHERE true`)
		return Pickup{State: PickupNotInstalled, Carriers: []PickupCarrier{}}, nil
	}
	if _, err := racing.svc.Change(racing.ctx, racing.actor, ActionSetPolicy, Mutation{Version: "1", Key: key(2), MarketID: "ca", Mode: "custom"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("a policy over changed markets: %v", err)
	}
	racing.svc.deps.Pickup = nil
	if version, policy := racing.markets(); version != 2 || policy["ca"] != "inherit/inherit" {
		t.Errorf("the markets document after the conflict: %d %v", version, policy)
	}
	if got := racing.get(); got.Version != "2" || len(in(got, "ca")) != 0 {
		t.Errorf("options were copied without the policy: %+v", got.Options)
	}
	if racing.audited("shipping.set_policy", "failed") != 1 {
		t.Errorf("the refused policy is not audited")
	}
}

// Shape rules of shipping.md "Option" are checked before anything is read
// or written: no revision.
func TestShippingShapeRules(t *testing.T) {
	h := newHarness(t)
	long := strings.Repeat("x", 101)
	weight := Rate{ID: "w", Type: "weight", Bands: []Band{{Minimum: "0", Cost: "4"}}}
	refuse := func(name string, m Mutation, field string) {
		t.Helper()
		var bad *InvalidError
		if _, err := h.svc.Change(h.ctx, h.actor, ActionSaveOption, m); !errors.As(err, &bad) || bad.Field == "" || bad.Message == "" || (field != "" && bad.Field != field) {
			t.Errorf("%s: %v (%+v)", name, err, bad)
		}
	}
	for name, change := range map[string]func(*Mutation){
		"blank title":          func(m *Mutation) { m.Title = "  " },
		"long title":           func(m *Mutation) { m.Title = long },
		"negative free over":   func(m *Mutation) { m.FreeOver = "-1" },
		"no rates":             func(m *Mutation) { m.Rates = nil },
		"too many rates":       func(m *Mutation) { m.Rates = make([]Rate, 21) },
		"unknown rate type":    func(m *Mutation) { m.Rates[0].Type = "formula" },
		"flat without cost":    func(m *Mutation) { m.Rates[0].Cost = "" },
		"flat with bands":      func(m *Mutation) { m.Rates[0].Bands = []Band{{Minimum: "0", Cost: "1"}} },
		"duplicate rate id":    func(m *Mutation) { m.Rates[1].ID = "base" },
		"bad rate id":          func(m *Mutation) { m.Rates[0].ID = "a b" },
		"too many collections": func(m *Mutation) { m.Rates[1].Collections = make([]int64, 51) },
		"bad location":         func(m *Mutation) { m.Rates[1].Locations = []int64{0} },
		"repeated location":    func(m *Mutation) { m.Rates[1].Locations = []int64{3, 3} },
		"no market":            func(m *Mutation) { m.MarketID = "" },
		"no status":            func(m *Mutation) { m.Enabled = nil },
		"negative id":          func(m *Mutation) { m.ID = -1 },
		"no intent":            func(m *Mutation) { m.Key = "short" },
		"no version":           func(m *Mutation) { m.Version = "" },
		// Delivery details are for flat rates; transit time is 1 to 99 business days.
		"details on weight":     func(m *Mutation) { w := weight; w.DeliveryDetails = "Signature"; m.Rates = []Rate{w} },
		"long details":          func(m *Mutation) { m.Rates[0].DeliveryDetails = long },
		"transit from zero":     func(m *Mutation) { m.Rates[0].TransitTime = &Transit{0, 2} },
		"transit reversed":      func(m *Mutation) { m.Rates[0].TransitTime = &Transit{5, 3} },
		"transit above 99 days": func(m *Mutation) { m.Rates[0].TransitTime = &Transit{1, 100} },
	} {
		m := standard("0", 1)
		change(&m)
		refuse(name, m, "")
	}
	for name, change := range map[string]func(*Mutation){
		"band rate without bands": func(m *Mutation) { m.Rates[0].Bands = nil },
		"band rate with a cost":   func(m *Mutation) { m.Rates[0].Cost = "3" },
		"overlapping bands":       func(m *Mutation) { m.Rates[0].Bands[1].Minimum = "5" },
		"band after unbounded":    func(m *Mutation) { m.Rates[1].Bands = []Band{{Minimum: "0", Cost: "1"}, {Minimum: "5", Cost: "2"}} },
		"empty band range":        func(m *Mutation) { m.Rates[0].Bands[0].Maximum = "0" },
		"too many bands":          func(m *Mutation) { m.Rates[1].Bands = make([]Band, 21) },
		"details on amount":       func(m *Mutation) { m.Rates[1].DeliveryDetails = "Signature" },
	} {
		m := ranged("0", 1)
		change(&m)
		refuse(name, m, "")
	}
	// An option prices one way: every rate has the type of the first. The first
	// rate is the option's price; each further one is a price for specific
	// products or locations and names them.
	limited := func(r Rate) Rate { r.ID, r.Collections = r.ID+"-7", []int64{7}; return r }
	flat := standard("0", 1).Rates[0]
	amount := ranged("0", 1).Rates[0]
	for name, tc := range map[string]struct {
		rates []Rate
		field string
	}{
		"amount beside flat":            {[]Rate{flat, limited(amount)}, "rates[1].type"},
		"flat beside weight":            {[]Rate{weight, limited(flat)}, "rates[1].type"},
		"weight beside amount":          {[]Rate{amount, limited(amount), limited(weight)}, "rates[2].type"},
		"a second flat price for all":   {[]Rate{flat, {ID: "again", Type: "flat", Cost: "7"}}, "rates[1].collections"},
		"a second weight price for all": {[]Rate{weight, {ID: "w2", Type: "weight", Bands: weight.Bands}}, "rates[1].collections"},
		"a third amount price for all":  {[]Rate{amount, limited(amount), {ID: "a3", Type: "amount", Bands: amount.Bands, Collections: []int64{}, Locations: []int64{}}}, "rates[2].collections"},
	} {
		m := standard("0", 1)
		m.Rates = tc.rates
		refuse(name, m, tc.field)
	}
	mixed := standard("0", 1)
	mixed.Rates = []Rate{flat, limited(amount)}
	var bad *InvalidError
	if _, err := h.svc.Change(h.ctx, h.actor, ActionSaveOption, mixed); !errors.As(err, &bad) || bad.Message != "Every price in a shipping option uses the same pricing." {
		t.Errorf("mixed pricing: %v", err)
	}
	mixed.Rates = []Rate{flat, {ID: "again", Type: "flat", Cost: "7"}}
	if _, err := h.svc.Change(h.ctx, h.actor, ActionSaveOption, mixed); !errors.As(err, &bad) || bad.Message != "Choose the products or locations this price is for." {
		t.Errorf("a further price for everything: %v", err)
	}
	for action, m := range map[string]Mutation{
		ActionDeleteOption:      {Version: "0", Key: key(3), MarketID: "us"},
		ActionReorderOptions:    {Version: "0", Key: key(4), MarketID: "us", IDs: []int64{11, 11}},
		ActionSetPolicy:         {Version: "0", Key: key(5), MarketID: "ca", Mode: "shared"},
		"save-pickup":           {Version: "0", Key: key(6), MarketID: "us"},
		"delete-conflict":       {Version: "0", Key: key(7), MarketID: "us"},
		"acknowledge-migration": {Version: "0", Key: key(8), MarketID: "us"},
	} {
		var bad *InvalidError
		if _, err := h.svc.Change(h.ctx, h.actor, action, m); !errors.As(err, &bad) {
			t.Errorf("%s accepted: %v", action, err)
		}
	}
	if revision, _ := h.runtime(); revision != 0 {
		t.Fatalf("a malformed change reached the store: revision=%d", revision)
	}

	saved := 0
	for name, rates := range map[string][]Rate{
		// The first rate may be for everything, whatever the type.
		"one flat rate":   {{ID: "f", Type: "flat", Cost: "0", TransitTime: &Transit{1, 1}, DeliveryDetails: "Leave at door"}},
		"one amount rate": {{ID: "a", Type: "amount", Bands: []Band{{Minimum: "0", Cost: "1"}}, TransitTime: &Transit{99, 99}}},
		"one weight rate": {{ID: "w", Type: "weight", Bands: []Band{{Minimum: "0", Cost: "4"}}, TransitTime: &Transit{1, 1}}},
		// Several rates of one type, the further ones for a collection or a location.
		"flat rates":   {flat, {ID: "f2", Type: "flat", Cost: "7", Collections: []int64{7}}, {ID: "f3", Type: "flat", Cost: "8", Locations: []int64{3}}},
		"amount rates": {amount, limited(amount)},
		"weight rates": {weight, {ID: "w2", Type: "weight", Bands: weight.Bands, Collections: []int64{7}}, {ID: "w3", Type: "weight", Bands: weight.Bands, Locations: []int64{3}}},
	} {
		saved++
		version, _ := h.runtime()
		m := standard(fmt.Sprint(version), 20+int(version))
		m.Title, m.Rates = name, rates
		if _, err := h.svc.Change(h.ctx, h.actor, ActionSaveOption, m); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
	// Names are stored trimmed; a ranged rate keeps no stray delivery details.
	padded := express(fmt.Sprint(saved), 30)
	padded.Title = "  Padded  "
	padded.Rates = []Rate{{ID: "a", Type: "amount", Bands: []Band{{Minimum: "0", Cost: "1"}}, DeliveryDetails: "  "}}
	got := h.change(ActionSaveOption, padded)
	if o := got.Options[len(got.Options)-1]; o.Title != "Padded" || o.Rates[0].DeliveryDetails != "" {
		t.Errorf("stored as typed: %+v", o)
	}
}
