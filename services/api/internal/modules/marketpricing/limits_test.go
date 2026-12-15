package marketpricing

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"io"
	"log/slog"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/markets"
	"tabcommerce.io/api/internal/modules/runtime"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func market(id string, primary bool, active bool, languages ...string) Market {
	return Market{ID: id, Primary: primary, Active: &active, Languages: languages}
}

// Additional markets are active non-primary markets; additional languages are
// distinct locales of active markets other than the site language.
func TestMarketCounts(t *testing.T) {
	markets := []Market{
		market("us", true, true, "en_US", "es_ES"),
		market("eu", false, true, "de_DE", "fr_FR", "en_US"),
		market("uk", false, true, "en_GB"),
		market("jp", false, false, "ja"),
		{ID: "legacy", Languages: []string{"de_DE"}}, // no active flag: active
	}
	if m, l := counts(markets, "en_US"); m != 3 || l != 4 {
		t.Fatalf("counts = %d markets, %d languages", m, l)
	}
}

// A save that raises a count above the plan is refused (before Woo is
// written); keeping or lowering a count is allowed even above the limit.
func TestMarketSaveRespectsPlanLimits(t *testing.T) {
	ctx := context.Background()
	store := uuid.New()
	refused := errors.New("402 limit_reached")
	var asked []string
	check := func(_ context.Context, s uuid.UUID, key string, want int64) error {
		asked = append(asked, key)
		if s != store {
			t.Fatalf("store %s", s)
		}
		if (key == limitMarkets && want > 3) || (key == limitLanguages && want > 3) {
			return refused
		}
		return nil
	}
	primary := market("us", true, true, "en_US")
	three := []Market{primary, market("a", false, true, "de_DE"), market("b", false, true, "fr_FR"), market("c", false, true, "es_ES")}
	four := append(append([]Market{}, three...), market("d", false, true, "en_US"))
	if err := checkLimits(ctx, check, store, "en_US", three, four); !errors.Is(err, refused) {
		t.Fatalf("fourth market: %v", err)
	}
	moreLanguages := append([]Market{}, three...)
	moreLanguages[1] = market("a", false, true, "de_DE", "it_IT")
	asked = nil
	if err := checkLimits(ctx, check, store, "en_US", three, moreLanguages); !errors.Is(err, refused) || len(asked) != 1 || asked[0] != limitLanguages {
		t.Fatalf("fourth language: %v asked %v", err, asked)
	}
	// Above the limit after a downgrade: renaming, or deactivating, is never refused.
	five := append(append([]Market{}, four...), market("e", false, true, "pt_PT"))
	renamed := append([]Market{}, five...)
	renamed[1].Name = "Germany"
	asked = nil
	if err := checkLimits(ctx, check, store, "en_US", five, renamed); err != nil || len(asked) != 0 {
		t.Fatalf("edit without raising: %v asked %v", err, asked)
	}
	fewer := append([]Market{}, five...)
	fewer[4] = market("d", false, false, "en_US")
	if err := checkLimits(ctx, check, store, "en_US", five, fewer); err != nil {
		t.Fatalf("deactivating: %v", err)
	}
	if err := checkLimits(ctx, nil, store, "en_US", three, five); err != nil {
		t.Fatalf("no check wired (OSS, billing off): %v", err)
	}
}

func shippingOnly(id string, countries ...string) Market {
	on := true
	return Market{ID: id, Active: &on, Countries: countries, Languages: []string{"fr_FR"}, Inheritance: &MarketInheritance{Currency: "inherit", Catalogs: "inherit", DomainLanguage: "inherit", Shipping: "custom"}}
}

// Shipping-only markets (inheriting currency, catalogs and domain/language)
// count neither as additional markets nor for their inherited languages.
func TestMarketCountsOnlyStorefrontMarkets(t *testing.T) {
	list := []Market{
		market("us", true, true, "en_US"),
		market("eu", false, true, "fr_FR", "de_DE"),
		shippingOnly("fr", "FR"),
		shippingOnly("de", "DE"),
		shippingOnly("ca", "CA"),
	}
	list[4].Languages = []string{"en_CA"} // inherited from a source that is not counted
	if m, l := counts(list, "en_US"); m != 1 || l != 2 {
		t.Fatalf("counts = %d markets, %d languages", m, l)
	}
	own := append([]Market{}, list...)
	own[2].Inheritance = &MarketInheritance{Currency: "inherit", Catalogs: "custom", DomainLanguage: "inherit", Shipping: "custom"}
	if m, _ := counts(own, "en_US"); m != 2 {
		t.Fatalf("a market with its own catalogs is a storefront: %d", m)
	}
}

// Sub-region markets (a state member) never count, even with a stored policy
// that would otherwise make them storefronts (market-inheritance.md "Sub-region markets").
func TestSubregionMarketsDoNotCount(t *testing.T) {
	list := []Market{market("us", true, true, "en_US"), market("west", false, true, "fr_FR")}
	list[1].Countries = []string{"US:CA", "US:OR"}
	if m, l := counts(list, "en_US"); m != 0 || l != 0 {
		t.Fatalf("counts = %d markets, %d languages", m, l)
	}
}

// At the plan limit, creating shipping-only markets is allowed, but a save that
// turns one into a storefront is refused with the limit error: the store's
// check is not asked and the markets document is not changed.
func TestBecomingStorefrontRespectsPlanLimit(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := context.Background()
	refused := errors.New("402 limit_reached")
	check := func(_ context.Context, _ uuid.UUID, key string, want int64) error {
		if key == limitMarkets && want > 1 {
			return refused
		}
		return nil
	}
	stored := `[` +
		`{"id":"us","name":"US","primary":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","price_adjustment_percent":0,"rounding":"none","languages":["en_US"]},` +
		`{"id":"eu","name":"Europe","primary":false,"countries":["FR","DE"],"currency":"EUR","currency_decimals":2,"rate":"0.9","price_adjustment_percent":0,"rounding":"none","languages":["fr_FR"]},` +
		`{"id":"fr","name":"France","primary":false,"countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"0.9","price_adjustment_percent":0,"rounding":"none","languages":["fr_FR"],"inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"custom"}}]`
	if _, err := db.Exec(ctx, `INSERT INTO store_markets ( markets) VALUES ( $1)`, stored); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := markets.New(markets.Deps{DB: db, Logger: logger, Audit: audit.New(audit.Deps{DB: db, Logger: logger}), Runtime: runtime.New(runtime.Deps{DB: db, Logger: logger}),
		Policy: NewPolicy(markets.PolicyDeps{Limits: check})})
	actor := audit.Actor{StoreID: store}
	basics := []markets.MarketInput{{ID: "us", Name: "US", Countries: []string{"US"}}, {ID: "eu", Name: "Europe", Countries: []string{"FR", "DE"}}, {ID: "fr", Name: "France", Countries: []string{"FR"}}}
	withDE := append(append([]markets.MarketInput{}, basics...), markets.MarketInput{ID: "de", Name: "Germany", Countries: []string{"DE"}})
	if out, err := service.Save(ctx, actor, markets.SaveInput{ExpectedVersion: "1", Markets: withDE}); err != nil || out.Version != "2" {
		t.Fatalf("shipping-only market at the limit: %v", err)
	}
	custom := "custom"
	own := append([]markets.MarketInput{}, basics...)
	own[2].Inheritance = &MarketInheritance{Currency: custom, Catalogs: "inherit", DomainLanguage: "inherit", Shipping: "custom"}
	own[2].Currency = &custom
	if _, err := service.Save(ctx, actor, markets.SaveInput{ExpectedVersion: "2", Markets: own}); !errors.Is(err, refused) {
		t.Fatalf("becoming a storefront above the limit: %v", err)
	}
	var version int64
	if err := db.QueryRow(ctx, `SELECT version FROM store_markets WHERE true`).Scan(&version); err != nil || version != 2 {
		t.Fatalf("a save above the limit changed the document: version %d (%v)", version, err)
	}
}
