// Package purchases manages physical replenishment plans and order forecasts.
// It has no access to saved payment references or checkout authority.
package purchases

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/sealedbox"
)

type Service struct {
	db    *pgxpool.Pool
	key   *sealedbox.PrivateKey
	probe func(context.Context) ([]string, error)
}

func (s *Service) WithReadiness(key *sealedbox.PrivateKey, probe func(context.Context) ([]string, error)) *Service {
	s.key = key
	s.probe = probe
	return s
}

func (s *Service) Missing(ctx context.Context) []string {
	missing := []string{}
	if s.probe == nil {
		missing = append(missing, "payments")
	} else if m, err := s.probe(ctx); err != nil {
		missing = append(missing, "payments")
	} else {
		missing = append(missing, m...)
	}
	if email.Managed() {
		cfg, err := (&email.Client{}).ManagedConfig(ctx)
		if err == nil && cfg.Configured() {
			return missing
		}
		return append(missing, "notification_receipt")
	}
	row, err := sqlc.New(s.db).GetNotificationSettings(ctx)
	if err == nil && s.key != nil && row.Revision == row.VerifiedRevision {
		if raw, err := s.key.Open(row.SealedConfig); err == nil {
			var cfg email.Config
			if json.Unmarshal(raw, &cfg) == nil && cfg.Configured() && cfg.Provider == "resend" && cfg.From != "" {
				return missing
			}
		}
	}
	return append(missing, "notification_receipt")
}

func New(db *pgxpool.Pool) *Service { return &Service{db: db} }

var ErrConflict = errors.New("purchase configuration unavailable or changed")

type Plan struct {
	ID                uuid.UUID         `json:"id,omitempty"`
	Version           int64             `json:"version,omitempty" minimum:"0"`
	ProductID         int64             `json:"product_id" minimum:"1"`
	VariantID         int64             `json:"variant_id,omitempty" minimum:"0"`
	Market            string            `json:"market_id" minLength:"1" maxLength:"128"`
	Currency          string            `json:"currency" enum:"USD"`
	Weeks             int32             `json:"weeks" enum:"4,6,8"`
	Discount          int32             `json:"discount_bps" minimum:"0" maximum:"9999"`
	Shipping          string            `json:"shipping_method" minLength:"1" maxLength:"128"`
	Terms             string            `json:"terms" minLength:"1" maxLength:"8192"`
	TermsTranslations map[string]string `json:"terms_translations,omitempty" doc:"Plan terms by storefront locale. An empty object removes all translations."`
	Enrolling         bool              `json:"enrolling"`
	Frozen            bool              `json:"frozen"`
}

type Switches struct {
	Enrolling  bool `json:"enrolling"`
	Notices    bool `json:"notices"`
	Charging   bool `json:"charging"`
	Extensions bool `json:"extensions"`
}

type Contract struct {
	ID          uuid.UUID  `json:"id"`
	PlanID      uuid.UUID  `json:"plan_id"`
	PlanVersion int64      `json:"plan_version"`
	Quantity    int64      `json:"quantity"`
	Weeks       int32      `json:"weeks"`
	NextDue     *time.Time `json:"next_due_at,omitempty"`
	Status      string     `json:"status"`
	Version     int64      `json:"version"`
	Reason      string     `json:"block_reason"`
	Cycle       int32      `json:"cycle"`
	CycleStatus string     `json:"cycle_status"`
	Order       int64      `json:"order_id,omitempty"`
}

type Forecast struct {
	ProductID      int64  `json:"product_id"`
	VariantID      int64  `json:"variant_id"`
	SKU            string `json:"sku"`
	Seven          int64  `json:"quantity_7d"`
	FourWeeks      int64  `json:"quantity_28d"`
	Available      int64  `json:"available"`
	ShortSeven     int64  `json:"short_7d"`
	ShortFourWeeks int64  `json:"short_28d"`
}

type PurchaseCohort struct {
	Product   int64 `json:"product_id"`
	Variant   int64 `json:"variant_id"`
	Round     int32 `json:"renewal"`
	Mature    int64 `json:"mature"`
	Observing int64 `json:"observing"`
	Fulfilled int64 `json:"fulfilled"`
}

type Workspace struct {
	Cohorts     []PurchaseCohort `json:"cohorts"`
	Settings    Switches         `json:"settings"`
	Quarantined bool             `json:"quarantined"`
	Plans       []Plan           `json:"plans"`
	Contracts   []Contract       `json:"contracts"`
	Forecast    []Forecast       `json:"forecast"`
}

type Summary struct {
	ID        uuid.UUID  `json:"id"`
	Status    string     `json:"status"`
	Version   int64      `json:"version"`
	NextDue   *time.Time `json:"next_due_at,omitempty"`
	Quantity  int64      `json:"quantity"`
	Weeks     int32      `json:"weeks"`
	ProductID int64      `json:"product_id"`
	VariantID int64      `json:"variant_id"`
	Orders    []int64    `json:"order_ids"`
}

func instant(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

func (s *Service) Read(ctx context.Context, id uuid.UUID) (Summary, error) {
	r, err := sqlc.New(s.db).ReadPurchaseContract(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Summary{}, ErrConflict
	}
	return Summary{r.ID, r.Status, r.Version, instant(r.NextDueAt), r.Quantity, r.Weeks, r.ProductID, r.Variant, r.OrderIds}, err
}

func (s *Service) Workspace(ctx context.Context, offset int32) (Workspace, error) {
	w := Workspace{Cohorts: []PurchaseCohort{}, Plans: []Plan{}, Contracts: []Contract{}, Forecast: []Forecast{}}
	q := sqlc.New(s.db)
	st, err := q.PurchaseSettings(ctx)
	if err != nil {
		return w, err
	}
	w.Settings = Switches{st.Enrolling, st.Notices, st.Charging, st.Extensions}
	w.Quarantined = st.Quarantined
	plans, err := q.PurchasePlans(ctx)
	if err != nil {
		return w, err
	}
	for _, p := range plans {
		var translations map[string]string
		if err := json.Unmarshal(p.TermsTranslations, &translations); err != nil {
			return w, err
		}
		w.Plans = append(w.Plans, Plan{p.ID, p.CurrentVersion, p.ProductID, p.Variant, p.MarketID, p.Currency, p.Weeks, p.DiscountBps, p.ShippingMethod, p.Terms, translations, p.Enrolling, p.Frozen})
	}
	contracts, err := q.PurchaseContracts(ctx, offset)
	if err != nil {
		return w, err
	}
	for _, c := range contracts {
		w.Contracts = append(w.Contracts, Contract{c.ID, c.PlanID, c.PlanVersion, c.Quantity, c.Weeks, instant(c.NextDueAt), c.Status, c.Version, c.BlockReason, c.Cycle, c.CycleStatus, c.OrderID})
	}
	demand, err := q.PurchaseForecast(ctx)
	if err != nil {
		return w, err
	}
	for _, d := range demand {
		w.Forecast = append(w.Forecast, Forecast{d.ProductID, d.VariantID, d.Sku, d.Seven, d.FourWeeks, d.Available, max(0, d.Seven-d.Available), max(0, d.FourWeeks-d.Available)})
	}
	cohorts, err := q.PurchaseCohorts(ctx)
	if err != nil {
		return w, err
	}
	for _, r := range cohorts {
		w.Cohorts = append(w.Cohorts, PurchaseCohort{r.ProductID, r.VariantID, r.Renewal, r.MatureCount, r.ObservingCount, r.FulfilledCount})
	}
	return w, nil
}

// Apply the storefront's exact market languages. An unchanged translation
// can survive a language being unpublished, including an emergency freeze.
func (p Plan) validateTranslations(ctx context.Context, q *sqlc.Queries, previous map[string]string) error {
	var changed []string
	for locale, text := range p.TermsTranslations {
		if strings.TrimSpace(text) == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 8192 || strings.ContainsRune(text, 0) {
			return ErrConflict
		}
		if previous[locale] != text {
			changed = append(changed, locale)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	markets, err := q.GetStoreMarkets(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	rows, err := catalogstock.MarketRows(markets.Markets)
	if err != nil {
		return err
	}
	for _, m := range rows {
		if m.ID != p.Market || !m.Storefront() {
			continue
		}
		for _, locale := range changed {
			if !slices.Contains(m.Languages, locale) {
				return ErrConflict
			}
		}
		return nil
	}
	return ErrConflict
}

func (s *Service) Publish(ctx context.Context, p Plan) (Plan, error) {
	if (p.ID == uuid.Nil) != (p.Version == 0) || p.Version < 0 || p.Currency != "USD" || strings.TrimSpace(p.Terms) == "" || strings.TrimSpace(p.Shipping) == "" || strings.TrimSpace(p.Market) == "" || p.Weeks != 4 && p.Weeks != 6 && p.Weeks != 8 || p.Discount < 0 || p.Discount >= 10000 {
		return Plan{}, ErrConflict
	}
	if p.Version == 0 {
		p.ID = uuid.New()
	}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var wasFrozen bool
		var previous map[string]string
		if p.Version > 0 {
			old, err := q.LockPurchasePlanVersion(ctx, sqlc.LockPurchasePlanVersionParams{ID: p.ID, CurrentVersion: p.Version})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrConflict
			}
			if err != nil {
				return err
			}
			wasFrozen = old.Frozen
			if old.Terms == p.Terms {
				if err := json.Unmarshal(old.TermsTranslations, &previous); err != nil {
					return err
				}
			}
		}
		if p.TermsTranslations == nil {
			p.TermsTranslations = previous
		}
		if p.TermsTranslations == nil {
			p.TermsTranslations = map[string]string{}
		}
		if err := p.validateTranslations(ctx, q, previous); err != nil {
			return err
		}
		translations, err := json.Marshal(p.TermsTranslations)
		if err != nil {
			return err
		}
		version, err := q.PublishPurchasePlan(ctx, sqlc.PublishPurchasePlanParams{ID: p.ID, Product: p.ProductID, Variant: p.VariantID, Market: p.Market, Currency: p.Currency, Weeks: p.Weeks, Discount: p.Discount, Shipping: p.Shipping, Terms: p.Terms, TermsTranslations: translations, Enrolling: p.Enrolling, Frozen: p.Frozen, Expected: p.Version})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		p.Version = version
		if p.Frozen || wasFrozen {
			return q.InvalidatePurchaseCommands(ctx, sqlc.InvalidatePurchaseCommandsParams{Plan: p.ID})
		}
		return nil
	})
	return p, err
}

func (s *Service) Configure(ctx context.Context, in Switches) error {
	current, err := sqlc.New(s.db).PurchaseSettings(ctx)
	if err != nil {
		return err
	}
	if (in.Charging && !current.Charging || in.Enrolling && !current.Enrolling) && len(s.Missing(ctx)) > 0 {
		return ErrConflict
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		n, err := q.ChangePurchaseSettings(ctx, sqlc.ChangePurchaseSettingsParams{Enrolling: in.Enrolling, Charging: in.Charging, Notices: in.Notices, Extensions: in.Extensions, OldEnrolling: current.Enrolling, OldCharging: current.Charging})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrConflict
		}
		if in.Charging != current.Charging {
			return q.InvalidatePurchaseCommands(ctx, sqlc.InvalidatePurchaseCommandsParams{AllPlans: true})
		}
		return nil
	})
}

func (s *Service) Stop(ctx context.Context, user, id uuid.UUID, version int64, action, reason string) error {
	reason = strings.TrimSpace(reason)
	state := map[string]string{"pause": "paused", "cancel": "cancelled"}[action]
	if state == "" || user == uuid.Nil || reason == "" || len(reason) > 1000 {
		return ErrConflict
	}
	_, err := sqlc.New(s.db).StopPurchaseContract(ctx, sqlc.StopPurchaseContractParams{ID: id, Expected: version, Actor: "staff:" + user.String(), Reason: reason, State: state})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	return err
}
