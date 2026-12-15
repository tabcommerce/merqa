package markets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/runtime"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

// storedRows is a store's market rows as the platform holds them: Store
// default, and a storefront with every paid group set (deliberately unusual
// encodings, and a key from an older version).
const storedRows = `[` +
	`{"active":true,"commerce":{},"inheritance":{"currency":"custom","catalogs":"custom","domain_language":"custom","shipping":"custom"},"parent_id":"","domain":"","id":"us","name":"United States","primary":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rate_mode":"manual","price_adjustment_percent":0,"rounding":"none","languages":["en_US"]},` +
	`{"active":true,"commerce":{"checkout":{"source":"custom","values":{"guest":"no"}}},"inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"custom"},"parent_id":"","domain":"shop.example.eu","id":"eu","name":"Europe","primary":false,"countries":["FR","DE"],"currency":"EUR","currency_decimals":3,"rate":"0.9200000000","rate_mode":"automatic","price_adjustment_percent":5.5,"rounding":"x99","languages":["fr_FR","de_DE"],"location_ids":[7,3]}]`

// storedFX is the provenance of the automatic market, fetched today, and of one that is gone.
func storedFX() string {
	return `{"eu":{"base":"USD","currency":"EUR","status":"current","date":"` + time.Now().UTC().Format(time.DateOnly) + `","provider":"frankfurter"},"gone":{"status":"failed"}}`
}

type harness struct {
	t       *testing.T
	ctx     context.Context
	db      *pgxpool.Pool
	store   uuid.UUID
	actor   audit.Actor
	logs    *strings.Builder
	runtime *runtime.Service
	svc     *Service
}

// newHarness is a store whose home country is the United States, with no markets document and no Woo
// connection: everything the module reads is the store's own rows.
func newHarness(t *testing.T) *harness { return newHarnessIn(t, "US") }

// newHarnessIn is a store with that home country; "" is a store that never saved its settings.
func newHarnessIn(t *testing.T, home string) *harness {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	if home != "" {
		if _, err := db.Exec(t.Context(), `INSERT INTO commerce.store_settings ( currency, price_decimals, base_country) VALUES ( 'USD', 2, $1)`, home); err != nil {
			t.Fatal(err)
		}
	}
	logs := &strings.Builder{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	applied := runtime.New(runtime.Deps{DB: db, Logger: logger})
	return &harness{t: t, ctx: context.Background(), db: db, store: store, actor: audit.Actor{StoreID: store}, logs: logs, runtime: applied,
		svc: New(Deps{DB: db, Logger: logger, Audit: audit.New(audit.Deps{DB: db, Logger: logger}), Runtime: applied})}
}

// withMarkets is a store whose markets document holds storedRows and storedFX.
func withMarkets(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.exec(`INSERT INTO store_markets ( markets, fx) VALUES ( $1, $2)`, storedRows, storedFX())
	return h
}

func (h *harness) exec(sql string, args ...any) {
	h.t.Helper()
	if _, err := h.db.Exec(h.ctx, sql, args...); err != nil {
		h.t.Fatal(err)
	}
}

type storedDocument struct {
	version int64
	rows    []map[string]json.RawMessage
	fx      map[string]json.RawMessage
	exists  bool
}

func (d storedDocument) ids() string {
	out := []string{}
	for _, row := range d.rows {
		out = append(out, strings.Trim(string(row["id"]), `"`))
	}
	return strings.Join(out, ",")
}

// document is the store's markets document in Postgres.
func (h *harness) document() storedDocument {
	h.t.Helper()
	var d storedDocument
	var rows, fx []byte
	err := h.db.QueryRow(h.ctx, `SELECT version, markets, fx FROM store_markets WHERE true`).Scan(&d.version, &rows, &fx)
	if err != nil {
		return d
	}
	d.exists = true
	if json.Unmarshal(rows, &d.rows) != nil || json.Unmarshal(fx, &d.fx) != nil {
		h.t.Fatalf("unreadable document: %s %s", rows, fx)
	}
	return d
}

// applied is the store's runtime revision and the revision its storefront directory was derived at.
func (h *harness) applied() (revision, delivered int64) {
	h.t.Helper()
	if err := h.db.QueryRow(h.ctx, `SELECT COALESCE(max(revision), 0), COALESCE(max(delivered_revision), 0) FROM store_runtime WHERE true`).Scan(&revision, &delivered); err != nil {
		h.t.Fatal(err)
	}
	return revision, delivered
}

// storefronts are the ids of the storefront markets in the store's derived directory.
func (h *harness) storefronts() string {
	h.t.Helper()
	dir, err := h.runtime.Directory(h.ctx, h.store)
	if err != nil {
		h.t.Fatal(err)
	}
	ids := []string{}
	for _, m := range dir.Markets {
		ids = append(ids, m.ID)
	}
	return strings.Join(ids, ",")
}

func (h *harness) audited(outcome string) int {
	h.t.Helper()
	var count int
	if err := h.db.QueryRow(h.ctx, `SELECT count(*) FROM audit_events WHERE action = 'markets.update' AND outcome = $1`, outcome).Scan(&count); err != nil {
		h.t.Fatal(err)
	}
	return count
}

func (h *harness) save(version string, markets ...MarketInput) (MarketSettings, error) {
	return h.svc.Save(h.ctx, h.actor, SaveInput{ExpectedVersion: version, Markets: markets})
}

// setShippingPolicy is the shipping editor's set-policy: the policy is written in the market's row and the
// runtime revision advances, in one transaction, and the runtime is applied.
func (h *harness) setShippingPolicy(market, mode string) {
	h.t.Helper()
	err := pgx.BeginFunc(h.ctx, h.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.BumpStoreRuntime(h.ctx); err != nil {
			return err
		}
		n, err := q.SetMarketShippingPolicy(h.ctx, sqlc.SetMarketShippingPolicyParams{MarketID: market, Mode: mode})
		if err == nil && n != 1 {
			err = fmt.Errorf("%d documents updated", n)
		}
		return err
	})
	if err == nil {
		err = h.runtime.Deliver(h.ctx, h.store)
	}
	if err != nil {
		h.t.Fatalf("set-policy %s %s: %v", market, mode, err)
	}
}

func ptr[T any](v T) *T { return &v }

func us() MarketInput { return MarketInput{ID: "us", Name: "United States", Countries: []string{"US"}} }
func eu() MarketInput { return MarketInput{ID: "eu", Name: "Europe", Countries: []string{"FR", "DE"}} }

func sameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// refusal is a list the market rules refused: 400 merqa_bad_request, as it always was.
func refusal(err error) string {
	var refused *adminerr.Error
	if !errors.As(err, &refused) || refused.Status != 400 || refused.Code != "merqa_bad_request" {
		return fmt.Sprintf("not a refusal of the rules: %v", err)
	}
	return refused.Message
}

// full is a policy that accepts every setting, as the paid editions' does.
type full struct{ Basic }

func (full) Check(context.Context, uuid.UUID, Change) error { return nil }

// CASE-MARKETS-STORED: the market list lives in Postgres. A read describes the
// stored document; a save stores the rows the rules answered, advances the
// document version and the runtime revision, and applies the runtime, which
// derives the storefront directory from the document.
func TestMarketsAreStoredOnThePlatform(t *testing.T) {
	h := withMarkets(t)
	read, err := h.svc.Get(h.ctx, h.store)
	if err != nil {
		t.Fatal(err)
	}
	if read.Version != "1" || read.Pending || len(read.Markets) != 2 || read.ShopCurrency != "USD" || read.SourceLocale != "en_US" || read.AvailableDomains == nil || read.Gateways == nil || read.Conflicts == nil {
		t.Fatalf("read: %+v", read)
	}
	if m := read.Markets[1]; m.ID != "eu" || m.Domain != "shop.example.eu" || m.Storefront == nil || !*m.Storefront || m.StorefrontID != "eu" || m.CurrencyDecimals != 3 || m.Rate != "0.9200000000" ||
		m.Commerce == nil || m.Commerce.Checkout == nil || m.Commerce.Checkout.Values["guest"] != "no" {
		t.Errorf("a described market: %+v", m)
	}
	if read.FX["eu"].Status != "current" || len(read.FX) != 1 || len(read.InertScopes) != 0 || read.Options == nil || len(read.CommerceOptions) != 2 {
		t.Errorf("described settings: %+v", read)
	}
	california := false
	for _, c := range read.Options.Countries {
		if c.Code == "US" {
			california = c.Name == "United States" && slices.Contains(c.States, MarketState{Code: "US:CA", Name: "California"})
		}
	}
	if !california || len(read.Options.Currencies) == 0 || len(read.Options.Languages) == 0 {
		t.Errorf("picker options: %d countries, %d currencies, %d languages", len(read.Options.Countries), len(read.Options.Currencies), len(read.Options.Languages))
	}
	// A read writes nothing.
	if revision, _ := h.applied(); revision != 0 || h.document().version != 1 {
		t.Errorf("a read wrote to the store: revision %d", revision)
	}

	saved, err := h.save("1", us(), MarketInput{ID: "eu", Name: "European Union", Countries: []string{"FR", "DE", "IT"}}, MarketInput{ID: "jp", Name: "Japan", Countries: []string{"JP"}, Active: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	// Postgres holds what the rules answered, one version on.
	doc := h.document()
	if doc.version != 2 || doc.ids() != "us,eu,jp" || string(doc.rows[1]["name"]) != `"European Union"` || string(doc.rows[1]["countries"]) != `["FR", "DE", "IT"]` || string(doc.rows[2]["active"]) != `false` {
		t.Fatalf("stored document: %d %v", doc.version, doc.rows)
	}
	// A stored row is exactly the stored keys, empty strings and empty objects included: the Storefront
	// reads the same document.
	for _, row := range doc.rows {
		if len(row) != len(requiredFields) || slices.ContainsFunc(requiredFields, func(key string) bool { return row[key] == nil }) {
			t.Errorf("a stored row lost or gained a key: %v", row)
		}
	}
	if japan := doc.rows[2]; string(japan["parent_id"]) != `""` || string(japan["domain"]) != `""` || string(japan["commerce"]) != `{}` || string(japan["currency"]) != `"USD"` ||
		string(japan["rate_mode"]) != `"manual"` || string(japan["price_adjustment_percent"]) != `0` || string(japan["languages"]) != `["en_US"]` {
		t.Errorf("a market created without paid settings: %v", japan)
	}
	// The provenance of the market that is still automatic stays; the one of a market that is gone does not.
	if len(doc.fx) != 1 || doc.fx["eu"] == nil {
		t.Errorf("stored provenance: %v", doc.fx)
	}
	// The runtime moved and was applied: the directory names the storefront markets of the new document.
	if revision, delivered := h.applied(); revision != 1 || delivered != 1 || h.storefronts() != "us,eu" {
		t.Fatalf("runtime: revision=%d delivered=%d storefronts=%s", revision, delivered, h.storefronts())
	}
	// The answer is the fresh settings.
	if saved.Version != "2" || saved.Pending || len(saved.Markets) != 3 || saved.Markets[1].Name != "European Union" || saved.Markets[2].ID != "jp" ||
		saved.Markets[2].Storefront == nil || *saved.Markets[2].Storefront || saved.Markets[2].StorefrontID != "us" {
		t.Fatalf("answer: %+v", saved)
	}
	if h.audited("succeeded") != 1 {
		t.Errorf("the save is not audited")
	}

	// Readers that only name the markets in use get the document's markets as
	// described (effective values), and nothing is written.
	active, err := h.svc.Active(h.ctx, h.store)
	if err != nil || len(active) != 2 || active[0].ID != "us" || active[1].ID != "eu" || active[1].Currency != "EUR" || h.document().version != 2 {
		t.Fatalf("active markets: %+v %v", active, err)
	}

	// Markets belong to their store.
	other := withMarkets(t)
	if doc := other.document(); doc.version != 1 || doc.ids() != "us,eu" {
		t.Errorf("another store's document changed: %d %s", doc.version, doc.ids())
	}
}

// CASE-MARKETS-STALE-REFUSED: a save made on an older version is a conflict
// and changes nothing, also when two saves race on the same version.
func TestStaleMarketsVersionIsRefused(t *testing.T) {
	h := withMarkets(t)
	if _, err := h.save("1", us(), eu()); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"1", "0", "3", "-1", "v1", "4d3fca0a"} {
		if _, err := h.save(version, us(), MarketInput{ID: "eu", Name: "Late", Countries: []string{"FR"}}); !errors.Is(err, ErrConflict) {
			t.Errorf("version %q: %v", version, err)
		}
	}
	doc := h.document()
	if revision, delivered := h.applied(); doc.version != 2 || string(doc.rows[1]["name"]) != `"Europe"` || revision != 1 || delivered != 1 {
		t.Fatalf("a stale save changed something: %d %v", doc.version, doc.rows[1])
	}
	if h.audited("failed") != 6 {
		t.Errorf("refused saves are audited")
	}

	// Two saves made on the same version: one wins, the other is a conflict.
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = h.save("2", us(), MarketInput{ID: "eu", Name: fmt.Sprintf("Racer %d", i), Countries: []string{"FR", "DE"}})
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
		} else if !errors.Is(err, ErrConflict) {
			t.Errorf("racing save: %v", err)
		}
	}
	if revision, _ := h.applied(); won != 1 || h.document().version != 3 || revision != 2 {
		t.Fatalf("%d racing saves won: version %d revision %d", won, h.document().version, revision)
	}
}

// CASE-MARKETS-CHECK-REFUSAL: a list the market rules refuse is answered with
// that refusal, status, code and message, and nothing is stored or applied.
// The same holds for a list the edition policy refuses.
func TestRefusedMarketsAreNotStored(t *testing.T) {
	h := withMarkets(t)
	// Content paths live under /pages and /blogs.
	h.exec(`INSERT INTO commerce.content_entries ( kind, title, slug, status) VALUES ( 'page', 'About', 'about', 'publish')`)
	unchanged := func(step string) {
		t.Helper()
		doc := h.document()
		raw, _ := json.Marshal(doc.rows)
		if revision, _ := h.applied(); doc.version != 1 || !sameJSON(raw, []byte(storedRows)) || len(doc.fx) != 2 || revision != 0 {
			t.Fatalf("%s: stored version %d rows %s revision %d", step, doc.version, raw, revision)
		}
	}
	refused := 0
	for _, tc := range []struct {
		market MarketInput
		want   string
	}{
		{MarketInput{ID: "fr", Name: "Refused", Countries: []string{"FR", "DE"}}, "Two markets cannot include exactly the same countries and regions."},
		{MarketInput{ID: "na", Name: "North America", Countries: []string{"US", "CA"}}, "North America includes every country of Store default. Remove Store default's countries from it; Store default sells there."},
		{MarketInput{ID: "xx", Name: "Nowhere", Countries: []string{"XX"}}, `Market 3: unknown country "XX".`},
		{MarketInput{ID: "tx", Name: "Texas", Countries: []string{"US:ZZ"}}, `Market 3: unknown state or province "US:ZZ".`},
		{MarketInput{ID: "Not An ID", Name: "Japan", Countries: []string{"JP"}}, "Market 3: id must be unique, lower case letters, digits and dashes."},
		{MarketInput{ID: "jp", Name: " ", Countries: []string{"JP"}}, "Market 3: name is required, at most 80 characters."},
		{MarketInput{ID: "cart", Name: "Japan", Countries: []string{"JP"}}, "cart is already a storefront path; choose another market id or language."},
		{MarketInput{ID: "pages", Name: "Japan", Countries: []string{"JP"}}, "pages is already a storefront path; choose another market id or language."},
	} {
		_, err := h.save("1", us(), eu(), tc.market)
		if got := refusal(err); got != tc.want {
			t.Errorf("%s: %s", tc.market.ID, got)
		}
		refused++
		unchanged("a list the rules refused: " + tc.market.ID)
	}
	if _, err := h.save("1", MarketInput{ID: "us", Name: "United States", Countries: []string{"US"}, Active: ptr(false)}, eu()); refusal(err) != "Store default must remain active." {
		t.Errorf("an inactive Store default: %v", err)
	}
	refused++
	unchanged("an inactive Store default")

	// The edition policy refuses before the rules are asked.
	var paid *PaidFieldError
	if _, err := h.save("1", us(), MarketInput{ID: "eu", Name: "Europe", Countries: []string{"FR", "DE"}, Currency: ptr("GBP")}); !errors.As(err, &paid) {
		t.Errorf("a paid setting in core: %v", err)
	}
	refused++
	unchanged("a list the policy refused")

	// The rules of the paid settings, for an edition that accepts them.
	h.svc.deps.Policy = full{}
	for name, tc := range map[string]struct {
		change func(*MarketInput)
		want   string
	}{
		"automatic rate":    {func(m *MarketInput) { m.Rate = ptr("0.95") }, "Switch to manual to change an automatic rate."},
		"unknown currency":  {func(m *MarketInput) { m.Currency = ptr("ZZZ") }, "Market 2: unknown currency."},
		"decimals":          {func(m *MarketInput) { m.CurrencyDecimals = ptr(5) }, "Market 2: currency_decimals is 0 to 4."},
		"x99 without cents": {func(m *MarketInput) { m.CurrencyDecimals = ptr(0) }, "Market 2: rounding is none, whole or x99 (x99 needs 2 or more decimals)."},
		"rate":              {func(m *MarketInput) { m.RateMode, m.Rate = ptr("manual"), ptr("-1") }, "Market 2: rate is a positive decimal string."},
		"rate mode":         {func(m *MarketInput) { m.RateMode = ptr("weekly") }, "Market 2: invalid rate mode."},
		"adjustment":        {func(m *MarketInput) { m.PriceAdjustmentPercent = ptr(250.0) }, "Market 2: price_adjustment_percent is -50 to 100."},
		"languages":         {func(m *MarketInput) { m.Languages = []string{"fr_FR", "fr_FR"} }, "Market 2: 1 to 10 distinct languages."},
		"locale":            {func(m *MarketInput) { m.Languages = []string{"French"} }, "Market 2: languages are locales such as fr_FR."},
		"domain":            {func(m *MarketInput) { m.Domain = ptr("Not A Host") }, "Market 2: domain must be a unique lowercase public hostname."},
		"partial policy":    {func(m *MarketInput) { m.Inheritance = &MarketInheritance{Currency: "custom"} }, "Invalid inheritance mode; Store default cannot inherit."},
		"commerce group": {func(m *MarketInput) {
			m.Commerce = &MarketCommerce{Taxes: &MarketCustomization{Source: "custom", Values: map[string]string{"display_shop": "gross"}}}
		}, "Unknown market setting or value."},
		"commerce source":    {func(m *MarketInput) { m.Commerce = &MarketCommerce{Taxes: &MarketCustomization{Source: "mine"}} }, "Invalid market customization."},
		"consent mode":       {func(m *MarketInput) { m.ConsentMode = "sometimes" }, "Market 2: invalid consent mode."},
		"shipping cost text": {func(m *MarketInput) { m.ShippingCostText = &map[string]string{"French": "x"} }, "Market 2: invalid shipping cost text."},
	} {
		market := eu()
		tc.change(&market)
		_, err := h.save("1", us(), market)
		if got := refusal(err); got != tc.want {
			t.Errorf("%s: %s", name, got)
		}
		refused++
		unchanged("a paid setting the rules refused: " + name)
	}
	if h.audited("succeeded") != 0 || h.audited("failed") != refused {
		t.Errorf("refused saves are audited as refused: %d of %d", h.audited("failed"), refused)
	}
}

// CASE-DEFAULT-MARKETS: a store without a document gets one on its first
// read: Store default as the store's own settings describe it, and an inactive
// International market holding the platform's destination list without the
// home country.
func TestNewStoreGetsDefaultMarkets(t *testing.T) {
	h := newHarness(t)
	read, err := h.svc.Get(h.ctx, h.store)
	if err != nil {
		t.Fatal(err)
	}
	doc := h.document()
	if !doc.exists || doc.version != 1 || doc.ids() != "us,international" || len(doc.fx) != 0 {
		t.Fatalf("default document: %+v", doc)
	}
	// Store default is the shop's home country, currency and language, without what a read derives.
	if row := doc.rows[0]; string(row["primary"]) != "true" || string(row["name"]) != `"United States"` || string(row["countries"]) != `["US"]` || string(row["currency"]) != `"USD"` ||
		string(row["languages"]) != `["en_US"]` || row["storefront"] != nil || row["storefront_id"] != nil || len(row) != len(requiredFields) {
		t.Errorf("Store default: %v", row)
	}
	raw, _ := json.Marshal(doc.rows[1])
	var international Market
	if err := json.Unmarshal(raw, &international); err != nil {
		t.Fatal(err)
	}
	if international.Name != "International" || international.Primary || international.Active == nil || *international.Active || international.Inheritance == nil ||
		*international.Inheritance != (MarketInheritance{Currency: "inherit", Catalogs: "inherit", DomainLanguage: "inherit", Shipping: "inherit"}) || IsStorefront(international) {
		t.Errorf("International is not an inactive shipping-only market: %s", raw)
	}
	if international.Currency != "USD" || international.CurrencyDecimals != 2 || international.Rate != "1" || international.RateMode != "manual" || international.Rounding != "none" ||
		international.PriceAdjustmentPercent != 0 || !slices.Equal(international.Languages, []string{"en_US"}) || international.Domain != "" || international.ParentID != "" || len(doc.rows[1]) != len(requiredFields) {
		t.Errorf("International's inherited settings: %s", raw)
	}
	if len(international.Countries) != len(InternationalCountries)-1 || slices.Contains(international.Countries, "US") || !slices.Contains(international.Countries, "CA") || !slices.Contains(international.Countries, "JP") {
		t.Errorf("International's countries: %v", international.Countries)
	}
	// The read answers the new document, applied.
	if revision, delivered := h.applied(); read.Version != "1" || read.Pending || len(read.Markets) != 2 || read.Markets[1].ID != "international" || revision != 1 || delivered != 1 || h.storefronts() != "us" {
		t.Fatalf("first read: %+v revision=%d delivered=%d", read, revision, delivered)
	}

	// A document is never added to: later reads store nothing, and a store that
	// deleted International does not get it back.
	if _, err := h.svc.Get(h.ctx, h.store); err != nil || h.document().version != 1 {
		t.Fatalf("a second read: version %d (%v)", h.document().version, err)
	}
	if _, err := h.save("1", MarketInput{ID: "us", Name: "Store default", Countries: []string{"US"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Get(h.ctx, h.store); err != nil || h.document().ids() != "us" {
		t.Errorf("International came back: %s (%v)", h.document().ids(), err)
	}
	existing := withMarkets(t)
	if _, err := existing.svc.Get(existing.ctx, existing.store); err != nil || existing.document().ids() != "us,eu" || existing.document().version != 1 {
		t.Errorf("a store with markets was given defaults: %s (%v)", existing.document().ids(), err)
	}

	// The home country is Store default's, whatever it is.
	canada := newHarnessIn(t, "CA")
	if _, err := canada.svc.Active(canada.ctx, canada.store); err != nil {
		t.Fatal(err)
	}
	if rows := canada.document().rows; len(rows) != 2 || string(rows[0]["id"]) != `"ca"` || string(rows[0]["countries"]) != `["CA"]` || strings.Contains(string(rows[1]["countries"]), `"CA"`) || !strings.Contains(string(rows[1]["countries"]), `"US"`) {
		t.Errorf("a Canadian store's defaults: %v", rows)
	}

	// A store that never said where it is: Store default sells nowhere yet, and International holds the whole list.
	unset := newHarnessIn(t, "")
	if _, err := unset.svc.Get(unset.ctx, unset.store); err != nil {
		t.Fatal(err)
	}
	if rows := unset.document().rows; len(rows) != 2 || string(rows[0]["id"]) != `"primary"` || string(rows[0]["countries"]) != `[]` || !strings.Contains(string(rows[1]["countries"]), `"US"`) || !strings.Contains(string(rows[1]["countries"]), `"CA"`) {
		t.Errorf("the defaults of a store without a home country: %v", rows)
	}

	// A page at /pages/international does not reserve /international.
	withPage := newHarness(t)
	withPage.exec(`INSERT INTO commerce.content_entries (kind, title, slug, status) VALUES ('page', 'International orders', 'international', 'publish')`)
	if got, err := withPage.svc.Get(withPage.ctx, withPage.store); err != nil || len(got.Markets) != 2 || withPage.document().ids() != "us,international" {
		t.Fatalf("page handle blocked market: %+v %v", got.Markets, err)
	}

	// Two first reads at once store one document.
	racing := newHarness(t)
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = racing.svc.Get(racing.ctx, racing.store)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Errorf("a racing first read: %v", err)
		}
	}
	if revision, _ := racing.applied(); racing.document().version != 1 || racing.document().ids() != "us,international" || revision != 1 {
		t.Errorf("racing first reads: version %d revision %d", racing.document().version, revision)
	}
}

// CASE-MARKET-DELETED: removing a market in a save deletes its shipping
// options in the same transaction; a save that is refused deletes nothing.
func TestRemovedMarketLosesItsShippingOptions(t *testing.T) {
	h := withMarkets(t)
	option := func(market, title string) {
		t.Helper()
		h.exec(`INSERT INTO shipping_options ( market_id, position, enabled, title, rates) VALUES ( $1, 1, true, $2, '[]')`, market, title)
	}
	options := func() string {
		t.Helper()
		var titles string
		if err := h.db.QueryRow(h.ctx, `SELECT COALESCE(string_agg(market_id || ':' || title, ',' ORDER BY market_id), '') FROM shipping_options WHERE true`).Scan(&titles); err != nil {
			t.Fatal(err)
		}
		return titles
	}
	option("us", "Standard")
	option("eu", "Colissimo")
	// Another store's options are not this save's to delete.
	other := withMarkets(t)
	other.exec(`INSERT INTO shipping_options ( market_id, position, enabled, title, rates) VALUES ( 'eu', 1, true, 'Theirs', '[]')`)

	// A refused save keeps every option.
	if _, err := h.save("0", us()); !errors.Is(err, ErrConflict) || options() != "eu:Colissimo,us:Standard" {
		t.Fatalf("a stale save deleted options: %v %s", err, options())
	}
	if _, err := h.save("1", us(), MarketInput{ID: "cart", Name: "Europe", Countries: []string{"FR"}}); !strings.HasPrefix(refusal(err), "cart is already a storefront path") || options() != "eu:Colissimo,us:Standard" {
		t.Fatalf("a save the rules refused deleted options: %v %s", err, options())
	}
	// Keeping the market keeps its options.
	if _, err := h.save("1", us(), eu()); err != nil || options() != "eu:Colissimo,us:Standard" {
		t.Fatalf("a save that removed no market: %v %s", err, options())
	}

	saved, err := h.save("2", us())
	if err != nil {
		t.Fatal(err)
	}
	if options() != "us:Standard" || h.document().ids() != "us" || len(saved.Markets) != 1 {
		t.Fatalf("after removing Europe: options %s markets %s", options(), h.document().ids())
	}
	// One revision carries the markets and the options together.
	if revision, delivered := h.applied(); revision != 2 || delivered != 2 || h.storefronts() != "us" {
		t.Errorf("runtime: revision=%d delivered=%d storefronts=%s", revision, delivered, h.storefronts())
	}
	var theirs int
	if err := other.db.QueryRow(other.ctx, `SELECT count(*) FROM shipping_options WHERE true`).Scan(&theirs); err != nil || theirs != 1 {
		t.Errorf("another store lost its options: %d (%v)", theirs, err)
	}
}

// during is a full policy that runs a step while a save is under review: after the save read the document
// and before it writes.
type during struct {
	full
	step func()
}

func (d *during) Check(context.Context, uuid.UUID, Change) error {
	if step := d.step; step != nil {
		d.step = nil
		step()
	}
	return nil
}

// The shipping policy belongs to the shipping editor (set-policy), not to the
// market form. Customizing a market's shipping does not make an open market
// form stale, and a markets save never changes an existing market's policy,
// whatever the form carries. Each kind of change advances the runtime
// revision, so each is applied.
func TestMarketSaveKeepsTheShippingPolicy(t *testing.T) {
	h := newHarness(t)
	h.svc.deps.Policy = full{}
	canada := `{"active":true,"commerce":{},"inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"inherit"},"parent_id":"","domain":"","id":"ca","name":"Canada","primary":false,"countries":["CA"],"currency":"USD","currency_decimals":2,"rate":"1","rate_mode":"manual","price_adjustment_percent":0,"rounding":"none","languages":["en_US"]}`
	var rows []json.RawMessage
	_ = json.Unmarshal([]byte(storedRows), &rows)
	document, _ := json.Marshal([]json.RawMessage{rows[0], json.RawMessage(canada)})
	h.exec(`INSERT INTO store_markets ( markets) VALUES ( $1)`, document)
	policy := func() string {
		t.Helper()
		var shipping string
		if err := h.db.QueryRow(h.ctx, `SELECT row -> 'inheritance' ->> 'shipping' FROM store_markets, jsonb_array_elements(markets) AS row WHERE row ->> 'id' = 'ca'`).Scan(&shipping); err != nil {
			t.Fatal(err)
		}
		return shipping
	}

	// The merchant opens the market's page: the form holds version 1.
	form, err := h.svc.Get(h.ctx, h.store)
	if err != nil || form.Version != "1" {
		t.Fatalf("read: %+v %v", form, err)
	}
	// Customize, in the page's Shipping section.
	h.setShippingPolicy("ca", "custom")
	if revision, delivered := h.applied(); h.document().version != 1 || policy() != "custom" || revision != 1 || delivered != 1 {
		t.Fatalf("after Customize: version %d policy %s revision %d delivered %d", h.document().version, policy(), revision, delivered)
	}
	// Save, with the version the form was opened at and the policy it still shows.
	follows := &MarketInheritance{Currency: "inherit", Catalogs: "inherit", DomainLanguage: "inherit", Shipping: "inherit"}
	saved, err := h.save("1", us(), MarketInput{ID: "ca", Name: "Canada and friends", Countries: []string{"CA", "MX"}, Inheritance: follows})
	if err != nil {
		t.Fatalf("a save after Customize: %v", err)
	}
	doc := h.document()
	if saved.Version != "2" || doc.version != 2 || policy() != "custom" || string(doc.rows[1]["name"]) != `"Canada and friends"` {
		t.Fatalf("after the save: version %d policy %s row %v", doc.version, policy(), doc.rows[1])
	}
	// The stored policy is the stored shipping group with the form's other groups: not the form's.
	var stored MarketInheritance
	if err := json.Unmarshal(doc.rows[1]["inheritance"], &stored); err != nil || stored != (MarketInheritance{Currency: "inherit", Catalogs: "inherit", DomainLanguage: "inherit", Shipping: "custom"}) ||
		saved.Markets[1].Inheritance == nil || saved.Markets[1].Inheritance.Shipping != "custom" {
		t.Errorf("stored policy %+v (%v), read %+v", stored, err, saved.Markets[1].Inheritance)
	}
	// The other groups of the policy are the form's to change.
	paid := &MarketInheritance{Currency: "custom", Catalogs: "inherit", DomainLanguage: "inherit", Shipping: "inherit"}
	if _, err := h.save("2", us(), MarketInput{ID: "ca", Name: "Canada", Countries: []string{"CA"}, Inheritance: paid}); err != nil {
		t.Fatal(err)
	}
	var currency string
	_ = h.db.QueryRow(h.ctx, `SELECT row -> 'inheritance' ->> 'currency' FROM store_markets, jsonb_array_elements(markets) AS row WHERE row ->> 'id' = 'ca'`).Scan(&currency)
	if currency != "custom" || policy() != "custom" {
		t.Errorf("a save of the currency group: currency %s shipping %s", currency, policy())
	}
	// A market the save creates has no stored policy: it starts as the request
	// says, and following when it says nothing.
	if _, err := h.save("3", us(), MarketInput{ID: "ca", Name: "Canada", Countries: []string{"CA"}}, MarketInput{ID: "mx", Name: "Mexico", Countries: []string{"MX"}}); err != nil {
		t.Fatal(err)
	}
	if doc := h.document(); doc.ids() != "us,ca,mx" || !strings.Contains(string(doc.rows[2]["inheritance"]), `"shipping": "inherit"`) || policy() != "custom" {
		t.Errorf("a new market's policy: %s", doc.rows[2]["inheritance"])
	}

	// Each save and the policy change advanced the runtime, and each was applied.
	if revision, delivered := h.applied(); revision != 4 || delivered != 4 {
		t.Fatalf("each save and the policy change advanced the runtime: %d applied %d", revision, delivered)
	}
	h.setShippingPolicy("ca", "inherit")
	if revision, delivered := h.applied(); policy() != "inherit" || h.document().version != 4 || revision != 5 || delivered != 5 {
		t.Fatalf("after following again: policy %s version %d revision %d delivered %d", policy(), h.document().version, revision, delivered)
	}

	// A policy change that lands while a save is under review is kept: the
	// save writes the policy stored at that moment, not the one it read.
	h.svc.deps.Policy = &during{step: func() { h.setShippingPolicy("ca", "custom") }}
	if _, err := h.save("4", us(), MarketInput{ID: "ca", Name: "Canada", Countries: []string{"CA"}}, MarketInput{ID: "mx", Name: "Mexico", Countries: []string{"MX"}}); err != nil {
		t.Fatalf("a save racing a policy change: %v", err)
	}
	if doc := h.document(); policy() != "custom" || doc.version != 5 {
		t.Errorf("the racing save wrote back the policy it read: %s (version %d)", policy(), doc.version)
	}

	// The same when the two writes overlap: a save's write that waits for a
	// policy change to commit stores the policy that change wrote.
	tx, err := h.db.Begin(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(h.ctx) }()
	if n, err := sqlc.New(tx).SetMarketShippingPolicy(h.ctx, sqlc.SetMarketShippingPolicyParams{MarketID: "ca", Mode: "inherit"}); err != nil || n != 1 {
		t.Fatalf("policy write: %d %v", n, err)
	}
	stale, _ := json.Marshal(h.document().rows) // read before the policy change committed: Canada is custom
	written := make(chan error, 1)
	go func() {
		_, err := sqlc.New(h.db).SaveStoreMarkets(h.ctx, sqlc.SaveStoreMarketsParams{ExpectedVersion: 5, Markets: stale, Fx: []byte(`{}`)})
		written <- err
	}()
	select {
	case err := <-written:
		t.Fatalf("the save's write did not wait for the policy change: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if err := tx.Commit(h.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	if doc := h.document(); policy() != "inherit" || doc.version != 6 || doc.ids() != "us,ca,mx" {
		t.Errorf("a save overlapping a policy change: policy %s version %d", policy(), doc.version)
	}
}

// The core (OSS) save manages name, countries, status and handle only: any
// paid setting in the request is refused before the rules are asked.
func TestBasicMarketsRefusePaidFields(t *testing.T) {
	h := withMarkets(t)
	base := func() []MarketInput { return []MarketInput{us(), eu()} }
	for name, change := range map[string]func(*MarketInput){
		"currency":   func(m *MarketInput) { m.Currency = ptr("GBP") },
		"rate":       func(m *MarketInput) { m.Rate = ptr("1.1") },
		"rate_mode":  func(m *MarketInput) { m.RateMode = ptr("manual") },
		"decimals":   func(m *MarketInput) { m.CurrencyDecimals = ptr(0) },
		"rounding":   func(m *MarketInput) { m.Rounding = ptr("none") },
		"adjustment": func(m *MarketInput) { m.PriceAdjustmentPercent = ptr(0.0) },
		"domain":     func(m *MarketInput) { m.Domain = ptr("") },
		"languages":  func(m *MarketInput) { m.Languages = []string{"fr_FR"} },
		"inheritance": func(m *MarketInput) {
			m.Inheritance = &MarketInheritance{Currency: "inherit", Catalogs: "inherit", DomainLanguage: "inherit", Shipping: "inherit"}
		},
		"commerce":         func(m *MarketInput) { m.Commerce = &MarketCommerce{Checkout: &MarketCustomization{Source: "inherit"}} },
		"primary":          func(m *MarketInput) { m.Primary = ptr(true) },
		"new paid market":  nil,
		"unchanged values": func(m *MarketInput) { m.Currency = ptr("EUR") },
	} {
		markets := base()
		if change == nil {
			markets = append(markets, MarketInput{ID: "uk", Name: "United Kingdom", Countries: []string{"GB"}, Currency: ptr("GBP")})
		} else {
			change(&markets[1])
		}
		_, err := h.save("1", markets...)
		var refused *PaidFieldError
		if !errors.As(err, &refused) || len(refused.Fields) == 0 {
			t.Errorf("%s: %v", name, err)
		}
	}
	if revision, _ := h.applied(); revision != 0 || h.document().version != 1 {
		t.Fatalf("a refused paid setting reached the document")
	}
	// Repeating the stored primary flag is not a change.
	markets := base()
	markets[0].Primary = ptr(true)
	markets[1].Primary = ptr(false)
	markets[1].Active = ptr(false)
	if _, err := h.save("1", markets...); err != nil {
		t.Fatalf("basic save: %v", err)
	}
}

// A core save rewrites only name, countries and status. Every stored paid
// setting is stored again exactly as it was, keys the platform does not know
// are dropped, and a market created here starts shipping-only.
func TestBasicSavePreservesPaidSettings(t *testing.T) {
	h := withMarkets(t)
	if _, err := h.save("1", us(), MarketInput{ID: "eu", Name: "European Union", Countries: []string{"FR", "DE", "IT"}, Active: ptr(false)}, MarketInput{ID: "it", Name: "Italy", Countries: []string{"IT"}}); err != nil {
		t.Fatal(err)
	}
	now := h.document().rows
	var was []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(storedRows), &was); err != nil || len(now) != 3 {
		t.Fatalf("stored rows: %d (%v)", len(now), err)
	}
	for i, id := range []string{"us", "eu"} {
		for key, value := range was[i] {
			switch key {
			case "location_ids":
				// Market locations were removed (inventory-operations.md "Order routing").
				if _, ok := now[i][key]; ok {
					t.Errorf("%s: legacy %s stored again", id, key)
				}
			case "name", "countries", "active":
			default:
				if !sameJSON(now[i][key], value) {
					t.Errorf("%s.%s = %s, stored %s", id, key, now[i][key], value)
				}
			}
		}
	}
	if len(now[0]) != len(was[0]) || len(now[1]) != len(was[1])-1 {
		t.Errorf("stored keys: %d and %d", len(now[0]), len(now[1]))
	}
	europe := now[1]
	if !sameJSON(europe["name"], []byte(`"European Union"`)) || !sameJSON(europe["countries"], []byte(`["FR","DE","IT"]`)) || string(europe["active"]) != `false` {
		t.Errorf("basic fields not applied: %s %s %s", europe["name"], europe["countries"], europe["active"])
	}
	if string(now[0]["active"]) != `true` {
		t.Errorf("omitted active not preserved: %s", now[0]["active"])
	}
	var created Market
	raw, _ := json.Marshal(now[2])
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	// Italy sits inside Europe: it takes Europe's money and language, and customizes nothing.
	if created.Primary || created.Inheritance == nil || *created.Inheritance != (MarketInheritance{Currency: "inherit", Catalogs: "inherit", DomainLanguage: "inherit", Shipping: "inherit"}) || IsStorefront(created) ||
		created.ParentID != "eu" || created.Currency != "EUR" || created.CurrencyDecimals != 3 || !slices.Equal(created.Languages, []string{"fr_FR", "de_DE"}) {
		t.Errorf("new market is not shipping-only: %s", raw)
	}
	for _, key := range []string{"storefront", "storefront_id", "location_ids"} {
		if _, ok := now[2][key]; ok {
			t.Errorf("new market stores %s", key)
		}
	}
}

type recordFails struct{ Basic }

func (recordFails) SaveDomains(context.Context, pgx.Tx, []Market) error {
	return ErrDomain
}

func TestRefusedDomainRollsBackMarketSave(t *testing.T) {
	h := withMarkets(t)
	h.svc.deps.Policy = recordFails{}
	_, err := h.save("1", us(), eu())
	if !errors.Is(err, ErrDomain) || h.document().version != 1 {
		t.Fatalf("refused market save: %v, version %d", err, h.document().version)
	}
}

func TestSupportCannotReassignOrRemoveMarketDomains(t *testing.T) {
	h := withMarkets(t)
	h.actor.SupportName = "Kim"
	h.svc.deps.Policy = full{}
	for _, markets := range [][]MarketInput{{us()}, {us(), {ID: "eu", Name: "Europe", Countries: []string{"FR", "DE"}, Domain: ptr("")}}} {
		if _, err := h.save("1", markets...); !errors.Is(err, ErrDomain) {
			t.Fatalf("expected domain refusal, got %v", err)
		}
	}
	if _, err := h.save("1", us(), eu()); err != nil {
		t.Fatal(err)
	}
}
