// Package markets manages a store's markets (architecture §5.6;
// market-inheritance.md "Storage and delivery"). The market list and its FX
// provenance are one document per store in PostgreSQL. The market rules are
// this package's: it checks a proposed list against the store's own settings
// and content (rules.go, hierarchy.go, legal.go) and describes a list for
// Admin (describe.go); the Storefront reads the same document.
//
// Every edition reads markets and saves their name, countries, status and
// handle (market-inheritance.md "Editions"). The save rules are a Policy: core
// refuses paid settings (Basic); the EE registration accepts the full payload
// and checks domains and plan limits.
package markets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/commerce"
	"tabcommerce.io/api/internal/modules/runtime"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type Deps struct {
	// PrimaryOnly matches the Storefront edition's directory policy.
	PrimaryOnly          bool
	TranslationReadiness func(context.Context, uuid.UUID, uuid.UUID, []string) (map[string]string, error)
	DB                   *pgxpool.Pool
	Audit                *audit.Log
	// Runtime delivers the store's runtime copy, which carries the markets.
	Runtime *runtime.Service
	Logger  *slog.Logger
	// Policy accepts or refuses saves; nil is Basic (core).
	Policy Policy
}

type Service struct{ deps Deps }

func New(d Deps) *Service {
	if d.Policy == nil {
		d.Policy = Basic{}
	}
	return &Service{deps: d}
}

// ErrConflict: the markets changed since the client read them.
var ErrConflict = errors.New("The markets were changed elsewhere since you opened them. Reload to see the latest version, then make your change again.")

// InternationalCountries are the countries of the International market a new
// store starts with (market-inheritance.md "Default markets"): the platform's
// list of common shipping destinations, less the store's home country, which
// is Store default's. The market is inactive until the merchant turns it on,
// and its countries are edited like any market's.
var InternationalCountries = []string{"AU", "AT", "BE", "CA", "CH", "CZ", "DE", "DK", "ES", "FI", "FR", "GB", "HK", "IE", "IL", "IT", "JP", "KR", "MY", "NL", "NO", "NZ", "PL", "PT", "SE", "SG", "US"}

// MarketInheritance is a market's policy; missing on a market means every group
// is its own (legacy). Shipping is custom or inherit only; legacy shared and
// locations are only read from older rows (shipping.md 2026-11-24).
type MarketInheritance struct {
	Currency       string `json:"currency" enum:"custom,inherit"`
	Catalogs       string `json:"catalogs" enum:"custom,inherit"`
	DomainLanguage string `json:"domain_language" enum:"custom,inherit"`
	Shipping       string `json:"shipping" enum:"custom,inherit"`
}

type MarketCustomization struct {
	Source string            `json:"source" enum:"inherit,custom"`
	Values map[string]string `json:"values" maxProperties:"50"`
}

// MarketCommerce is a market's customizations of store settings: tax display
// and checkout/account preferences (market-inheritance.md "Commercial settings
// and activation"). Policies and payment methods are store-wide.
type MarketCommerce struct {
	Taxes    *MarketCustomization `json:"taxes,omitempty"`
	Checkout *MarketCustomization `json:"checkout,omitempty"`
}

type MarketCommerceGroup struct {
	ID     string           `json:"id" enum:"taxes,checkout"`
	Label  string           `json:"label"`
	Fields []commerce.Field `json:"fields"`
}

type CheckoutPolicies struct {
	ShowSummary   *bool             `json:"show_summary,omitempty"`
	Links         *[]string         `json:"links,omitempty" maxItems:"4" uniqueItems:"true"`
	Introductions map[string]string `json:"introductions,omitempty" maxProperties:"20"`
}

type ConfirmationPolicies struct {
	Default map[string]string            `json:"default,omitempty" maxProperties:"4"`
	Locales map[string]map[string]string `json:"locales,omitempty" maxProperties:"20"`
}

type CheckoutAcknowledgementDefinition struct {
	ID           string            `json:"id" pattern:"^[a-z][a-z0-9_-]{0,39}$"`
	Text         string            `json:"text" minLength:"1" maxLength:"500"`
	Translations map[string]string `json:"translations,omitempty" maxProperties:"20"`
	Required     bool              `json:"required"`
	DigitalOnly  bool              `json:"digital_only"`
	Policies     []string          `json:"policies,omitempty" maxItems:"4" uniqueItems:"true"`
}

// CheckoutButton contains only the merchant's explicit choices.
type CheckoutButton struct {
	Enabled *bool             `json:"enabled,omitempty"`
	Labels  map[string]string `json:"labels,omitempty" maxProperties:"20"`
}

// Market is a market as Admin reads it: the stored row with the values in effect.
type Market struct {
	ConsentMode                   string                              `json:"consent_mode,omitempty" enum:"required,legacy"`
	EffectiveConsentMode          string                              `json:"effective_consent_mode" enum:"required,legacy"`
	ConfirmationPolicies          *ConfirmationPolicies               `json:"confirmation_policies,omitempty"`
	EffectiveConfirmationPolicies *ConfirmationPolicies               `json:"effective_confirmation_policies,omitempty"`
	CheckoutPolicies              *CheckoutPolicies                   `json:"checkout_policies,omitempty"`
	EffectiveCheckoutPolicies     *CheckoutPolicies                   `json:"effective_checkout_policies,omitempty"`
	CheckoutAcknowledgements      []CheckoutAcknowledgementDefinition `json:"checkout_acknowledgements,omitempty" maxItems:"10"`
	CheckoutButton                *CheckoutButton                     `json:"checkout_button,omitempty"`
	EffectiveCheckoutButton       *CheckoutButton                     `json:"effective_checkout_button,omitempty"`
	ShippingCostText              map[string]string                   `json:"shipping_cost_text,omitempty" maxProperties:"10" doc:"Plain-text shipping charges or thresholds for each storefront language"`
	WithdrawalSource              string                              `json:"withdrawal_source,omitempty"`
	ShowUnitPrice                 *bool                               `json:"show_unit_price,omitempty" doc:"Explicit override for the storefront unit price disclosure"`
	ShowTaxShippingNotice         *bool                               `json:"show_tax_shipping_notice,omitempty" doc:"Explicit override for the storefront tax shipping notice disclosure"`
	ShowDeliveryTime              *bool                               `json:"show_delivery_time,omitempty" doc:"Explicit override for the storefront delivery time disclosure"`
	ShowLowestPriorPrice          *bool                               `json:"show_lowest_prior_price,omitempty" doc:"Explicit override for the storefront prior-price disclosure"`
	EffectiveUnitPrice            bool                                `json:"effective_unit_price" doc:"Whether this market displays the unit price"`
	EffectiveTaxShippingNotice    bool                                `json:"effective_tax_shipping_notice" doc:"Whether this market displays the tax shipping notice"`
	EffectiveDeliveryTime         bool                                `json:"effective_delivery_time" doc:"Whether this market displays the delivery time"`
	EffectiveLowestPriorPrice     bool                                `json:"effective_lowest_prior_price" doc:"Whether this market displays the prior selling price"`
	WithdrawalEnabled             bool                                `json:"withdrawal_enabled"`
	Active                        *bool                               `json:"active,omitempty"`
	Commerce                      *MarketCommerce                     `json:"commerce,omitempty"`
	Inheritance                   *MarketInheritance                  `json:"inheritance,omitempty"`
	ParentID                      string                              `json:"parent_id,omitempty"`
	Domain                        string                              `json:"domain,omitempty"`
	RateMode                      string                              `json:"rate_mode,omitempty"`
	ID                            string                              `json:"id"`
	Name                          string                              `json:"name"`
	Primary                       bool                                `json:"primary"`
	Countries                     []string                            `json:"countries"`
	Currency                      string                              `json:"currency"`
	CurrencyDecimals              int                                 `json:"currency_decimals"`
	Rate                          string                              `json:"rate"`
	PriceAdjustmentPercent        float64                             `json:"price_adjustment_percent"`
	Rounding                      string                              `json:"rounding"`
	Languages                     []string                            `json:"languages"`
	// Derived on read, never saved.
	Storefront   *bool  `json:"storefront,omitempty"`
	StorefrontID string `json:"storefront_id,omitempty"`
}

// MarketInput is one market of a save. A field left out keeps the stored
// value; id, name and countries are always sent. Everything other than id,
// name, countries, active and primary is a paid setting.
var ErrDisclosureChoice = errors.New("choose a disclosure source and supply a boolean for a new custom setting")

type MarketInput struct {
	LowestPriorPriceSource   string                               `json:"lowest_prior_price_source,omitempty" enum:"inherit,custom" doc:"Regional default or explicit merchant choice"`
	UnitPriceSource          string                               `json:"unit_price_source,omitempty" enum:"inherit,custom" doc:"Regional default or explicit merchant choice"`
	TaxShippingNoticeSource  string                               `json:"tax_shipping_notice_source,omitempty" enum:"inherit,custom" doc:"Regional default or explicit merchant choice"`
	DeliveryTimeSource       string                               `json:"delivery_time_source,omitempty" enum:"inherit,custom" doc:"Regional default or explicit merchant choice"`
	ConsentMode              string                               `json:"consent_mode,omitempty" enum:"auto,required,legacy"`
	ConfirmationPolicies     *ConfirmationPolicies                `json:"confirmation_policies,omitempty"`
	CheckoutPolicies         *CheckoutPolicies                    `json:"checkout_policies,omitempty"`
	CheckoutAcknowledgements *[]CheckoutAcknowledgementDefinition `json:"checkout_acknowledgements,omitempty" maxItems:"10"`
	CheckoutButton           *CheckoutButton                      `json:"checkout_button,omitempty"`
	ShippingCostText         *map[string]string                   `json:"shipping_cost_text,omitempty" maxProperties:"10" doc:"Plain-text shipping charges or thresholds for each storefront language"`
	WithdrawalSource         string                               `json:"withdrawal_source,omitempty"`
	ShowUnitPrice            *bool                                `json:"show_unit_price,omitempty" doc:"Explicit override for the storefront unit price disclosure"`
	ShowTaxShippingNotice    *bool                                `json:"show_tax_shipping_notice,omitempty" doc:"Explicit override for the storefront tax shipping notice disclosure"`
	ShowDeliveryTime         *bool                                `json:"show_delivery_time,omitempty" doc:"Explicit override for the storefront delivery time disclosure"`
	ShowLowestPriorPrice     *bool                                `json:"show_lowest_prior_price,omitempty" doc:"Explicit override for the storefront prior-price disclosure"`
	WithdrawalEnabled        *bool                                `json:"withdrawal_enabled,omitempty"`
	ID                       string                               `json:"id"`
	Name                     string                               `json:"name"`
	Countries                []string                             `json:"countries"`
	Active                   *bool                                `json:"active,omitempty"`
	Primary                  *bool                                `json:"primary,omitempty"`
	Inheritance              *MarketInheritance                   `json:"inheritance,omitempty"`
	Commerce                 *MarketCommerce                      `json:"commerce,omitempty"`
	Domain                   *string                              `json:"domain,omitempty"`
	RateMode                 *string                              `json:"rate_mode,omitempty"`
	Currency                 *string                              `json:"currency,omitempty"`
	CurrencyDecimals         *int                                 `json:"currency_decimals,omitempty"`
	Rate                     *string                              `json:"rate,omitempty"`
	PriceAdjustmentPercent   *float64                             `json:"price_adjustment_percent,omitempty"`
	Rounding                 *string                              `json:"rounding,omitempty"`
	Languages                []string                             `json:"languages,omitempty"`
}

type MarketCountry struct {
	Code   string        `json:"code"`
	Name   string        `json:"name"`
	States []MarketState `json:"states"`
}

// MarketState is a state or province; Code is the member code CC:SS.
type MarketState struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type MarketCurrency struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	Symbol string `json:"symbol"`
}

type MarketLanguage struct {
	Locale string `json:"locale"`
	Name   string `json:"name"`
}

type MarketOptions struct {
	Countries  []MarketCountry  `json:"countries"`
	Currencies []MarketCurrency `json:"currencies"`
	Languages  []MarketLanguage `json:"languages"`
}

// InertScope is a custom-data market document or a discount scoped to a
// shipping-only market, where it has no effect (shipping.md "Inert scopes").
// One is listed per market and resource (at most 100); Admin shows them.
type InertScope struct {
	MarketID string `json:"market_id"`
	Kind     string `json:"kind"`
	ID       int64  `json:"id"`
	Name     string `json:"name"`
}

type FXState struct {
	Status    string `json:"status"`
	Provider  string `json:"provider,omitempty"`
	Date      string `json:"date,omitempty"`
	CheckedAt string `json:"checked_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	Error     string `json:"error,omitempty"`
}

type GatewayCurrencies struct {
	Decimals    map[string]int `json:"decimals,omitempty" doc:"Required currency precision for each supported provider currency."`
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Status      string         `json:"status"`
	Currencies  []string       `json:"currencies"`
	Conditional []string       `json:"conditional"`
	Message     string         `json:"message"`
}

type MarketSettings struct {
	CommerceOptions  []MarketCommerceGroup `json:"commerce_options,omitempty"`
	AvailableDomains []string              `json:"available_domains"`
	Gateways         []GatewayCurrencies   `json:"gateways"`

	FX map[string]FXState `json:"fx,omitempty"`

	// Version is the markets document's version; Pending says its runtime
	// copy has not been applied yet.
	Version      string         `json:"version"`
	Pending      bool           `json:"pending"`
	ShopCurrency string         `json:"shop_currency"`
	SourceLocale string         `json:"source_locale"`
	Markets      []Market       `json:"markets"`
	Conflicts    []string       `json:"conflicts"`
	Options      *MarketOptions `json:"options,omitempty"`
	InertScopes  []InertScope   `json:"inert_scopes,omitempty"`
}

type SaveInput struct {
	ExpectedVersion string
	Markets         []MarketInput
}

// document is a store's markets document as Postgres holds it: its version,
// the stored rows and their provenance, and whether the store's runtime copy
// has not been delivered yet.
type document struct {
	version int64
	rows    json.RawMessage
	fx      json.RawMessage
	pending bool
}

// document reads the store's markets document. A store without one gets its
// default markets first (market-inheritance.md "Default markets").
func (s *Service) document(ctx context.Context, store uuid.UUID) (document, error) {
	q := sqlc.New(s.deps.DB)
	row, err := q.GetStoreMarkets(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		if err = s.seed(ctx, store); err != nil {
			return document{}, err
		}
		row, err = q.GetStoreMarkets(ctx)
	}
	return document{version: row.Version, rows: row.Markets, fx: row.Fx, pending: row.Pending}, err
}

// seed stores a new store's first document: Store default as the store's
// settings describe it (home country, shop currency, language) and
// International, an inactive market that inherits everything and holds
// InternationalCountries without Store default's. The rules check the rows
// like any save. If they refuse International,
// Store default is stored alone. Two first reads at once store one document.
func (s *Service) seed(ctx context.Context, store uuid.UUID) error {
	sh, err := readShop(ctx, sqlc.New(s.deps.DB))
	if err != nil {
		return err
	}
	rows, err := seedRows(sh, store, nil, s.deps.Logger)
	if err != nil {
		return err
	}
	created := false
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		inserted, err := q.SeedStoreMarkets(ctx, sqlc.SeedStoreMarketsParams{Markets: rows, Fx: emptyObject})
		if err != nil || inserted == 0 {
			return err
		}
		created = true
		_, err = q.BumpStoreRuntime(ctx)
		return err
	})
	if err == nil && created {
		_ = s.deps.Runtime.Deliver(ctx, store)
	}
	return err
}

func seedRows(sh shop, store uuid.UUID, languages []string, logger *slog.Logger) ([]byte, error) {
	home := resolve(sh.withShopMoney(sh.defaultRows()))[0]
	if len(languages) > 0 {
		home.Languages = languages
	}
	international := map[string]any{
		"id": "international", "name": "International", "primary": false, "active": false,
		"countries":   slices.DeleteFunc(slices.Clone(InternationalCountries), func(c string) bool { return slices.Contains(home.Countries, c) }),
		"inheritance": shippingOnly, "commerce": struct{}{}, "parent_id": "", "domain": "",
		"currency": home.Currency, "currency_decimals": home.CurrencyDecimals, "languages": home.Languages,
		"rate": "1", "rate_mode": "manual", "price_adjustment_percent": 0, "rounding": "none",
	}
	check := func(rows ...any) ([]row, error) {
		proposed, err := json.Marshal(rows)
		if err != nil {
			return nil, err
		}
		// previous is null: the store has no document yet.
		checked, _, err := sh.checked(proposed, nil, emptyObject)
		return checked, err
	}
	checked, err := check(home, international)
	var refused *adminerr.Error
	if errors.As(err, &refused) && refused.Status >= 400 && refused.Status < 500 {
		if logger != nil {
			logger.Warn("the default International market was refused; the store starts with Store default alone", "store_id", store, "status", refused.Status, "code", refused.Code, "reason", refused.Message)
		}
		checked, err = check(home)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(checked)
}

var emptyObject = json.RawMessage(`{}`)

// object is fx as a JSON object: an empty map was once written as a list.
func object(fx json.RawMessage) json.RawMessage {
	if trimmed := bytes.TrimSpace(fx); len(trimmed) == 0 || trimmed[0] != '{' {
		return emptyObject
	}
	return fx
}

// read is the store's document and the settings Admin reads of it: the rules'
// description, under the document's version, completed by the policy.
func (s *Service) read(ctx context.Context, store uuid.UUID) (MarketSettings, document, error) {
	doc, err := s.document(ctx, store)
	if err != nil {
		return MarketSettings{}, doc, err
	}
	sh, err := readShop(ctx, sqlc.New(s.deps.DB))
	if err != nil {
		return MarketSettings{}, doc, err
	}
	out, err := s.describe(ctx, store, sh, doc)
	return out, doc, err
}

func (s *Service) describe(ctx context.Context, store uuid.UUID, sh shop, doc document) (MarketSettings, error) {
	rows, err := sh.stored(doc.rows)
	if err != nil {
		return MarketSettings{}, err
	}
	out := sh.describe(rows, object(doc.fx), time.Now())
	if out.InertScopes, err = s.inertScopes(ctx, sqlc.New(s.deps.DB), store, out.Markets); err != nil {
		return MarketSettings{}, err
	}
	out.Version, out.Pending = strconv.FormatInt(doc.version, 10), doc.pending
	out.AvailableDomains = []string{}
	return out, s.deps.Policy.Read(ctx, store, &out)
}

func (s *Service) Get(ctx context.Context, store uuid.UUID) (MarketSettings, error) {
	out, _, err := s.read(ctx, store)
	return out, err
}

// Active is the store's markets that are in use, for readers that only need to name them (the public
// API's restricted GET /markets): the document's markets as the rules describe them, so a market that
// inherits its currency or languages names the ones in effect.
func (s *Service) Active(ctx context.Context, store uuid.UUID) ([]Market, error) {
	settings, _, err := s.read(ctx, store)
	if err != nil {
		return nil, err
	}
	out := make([]Market, 0, len(settings.Markets))
	for _, m := range settings.Markets {
		if m.Active == nil || *m.Active {
			out = append(out, m)
		}
	}
	return out, nil
}

// Save replaces the markets when the document is still at the version the
// client read. Each requested market is written onto its stored row, so
// settings the request does not name go back exactly as stored; markets left
// out are removed, and their shipping options with them. The rules check the
// proposed list; what they answer is stored, the runtime revision advances in
// the same transaction, and the runtime is applied.
func (s *Service) Save(ctx context.Context, a audit.Actor, in SaveInput) (MarketSettings, error) {
	var before MarketSettings
	var saved []Market
	out, err := s.save(ctx, a, in, &before, &saved)
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "markets.update", ResourceType: "markets", Request: in.Markets, Before: before.Markets, After: saved}, err)
	return out, err
}

func (s *Service) save(ctx context.Context, actor audit.Actor, in SaveInput, before *MarketSettings, saved *[]Market) (MarketSettings, error) {
	store := actor.StoreID
	doc, err := s.document(ctx, store)
	if err != nil {
		return MarketSettings{}, err
	}
	// The compare-and-set in the transaction decides; this answers a stale
	// save before anything else is read.
	expected, err := strconv.ParseInt(in.ExpectedVersion, 10, 64)
	if err != nil || expected != doc.version {
		return MarketSettings{}, ErrConflict
	}
	sh, err := readShop(ctx, sqlc.New(s.deps.DB))
	if err != nil {
		return MarketSettings{}, err
	}
	if *before, err = s.describe(ctx, store, sh, doc); err != nil {
		return MarketSettings{}, err
	}
	var stored []map[string]json.RawMessage
	if err := json.Unmarshal(doc.rows, &stored); err != nil {
		return MarketSettings{}, err
	}
	payload, proposed, err := merge(stored, in.Markets, before.Markets)
	if err != nil {
		return MarketSettings{}, err
	}
	if err := s.deps.Policy.Check(ctx, store, Change{Before: *before, Request: in.Markets, Proposed: proposed}); err != nil {
		return MarketSettings{}, err
	}
	rows, err := json.Marshal(payload)
	if err != nil {
		return MarketSettings{}, err
	}
	// The market rules answer the rows and provenance to store, or the
	// refusal, with its status and message.
	checked, provenance, err := sh.checked(rows, doc.rows, object(doc.fx))
	if err != nil {
		return MarketSettings{}, err
	}
	checkedRows, err := json.Marshal(checked)
	if err != nil {
		return MarketSettings{}, err
	}
	checkedFX, err := json.Marshal(provenance)
	if err != nil {
		return MarketSettings{}, err
	}
	var kept []Market
	if err := json.Unmarshal(checkedRows, &kept); err != nil || len(kept) == 0 {
		return MarketSettings{}, fmt.Errorf("markets: the check answered no markets to store (%v)", err)
	}
	if err := audit.CheckSupportReplacement(actor, before.Markets, kept, func(m Market) string { return m.ID }); err != nil {
		return MarketSettings{}, err
	}
	if actor.SupportName != "" && !sameMarketDomains(before.Markets, kept) {
		return MarketSettings{}, ErrDomain
	}
	keep := make([]string, 0, len(kept))
	for _, m := range kept {
		keep = append(keep, m.ID)
	}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		if err := s.deps.Policy.SaveDomains(ctx, tx, kept); err != nil {
			return err
		}
		if err := s.deps.Policy.ReconcileCatalogs(ctx, tx, store, before.Markets, kept); err != nil {
			return err
		}
		q := sqlc.New(tx)
		// Keep the runtime -> markets order shared with shipping writes.
		if _, err := q.BumpStoreRuntime(ctx); err != nil {
			return err
		}
		if _, err := q.SaveStoreMarkets(ctx, sqlc.SaveStoreMarketsParams{ExpectedVersion: expected, Markets: checkedRows, Fx: checkedFX}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrConflict
			}
			return err
		}
		// Deleting a market deletes its options (shipping.md "Option").
		_, err := q.DeleteShippingOptionsOfRemovedMarkets(ctx, keep)
		return err
	})
	if err != nil {
		return MarketSettings{}, err
	}
	*saved = kept
	_ = s.deps.Runtime.Deliver(ctx, store)
	out, _, err := s.read(ctx, store)
	return out, err
}

// Compare the normalized document, including removals and inherited values.
func sameMarketDomains(before, after []Market) bool {
	domains := map[string]string{}
	for _, m := range before {
		if m.Domain != "" {
			domains[m.ID] = m.Domain
		}
	}
	for _, m := range after {
		if domains[m.ID] != m.Domain {
			return false
		}
		delete(domains, m.ID)
	}
	return len(domains) == 0
}
