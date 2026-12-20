package cart

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/domain/commerce/replenishment"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

type PurchaseContracts struct {
	StripeKey     string             `json:"stripe_publishable_key"`
	StripeAccount string             `json:"stripe_account,omitempty"`
	Contracts     []PurchaseContract `json:"contracts"`
}

type PurchaseContract struct {
	ProductTitle string            `json:"product_title"`
	VariantTitle string            `json:"variant_title,omitempty"`
	SampleOrder  bool              `json:"sample_order"`
	FirstPaid    bool              `json:"first_paid"`
	PaymentOrder string            `json:"payment_order"`
	RetryOrder   string            `json:"retry_order"`
	RetryTotal   int64             `json:"retry_total"`
	NoticeTotal  *int64            `json:"notice_total,omitempty"`
	Terms        string            `json:"terms"`
	AcceptedAt   time.Time         `json:"accepted_at"`
	Processing   bool              `json:"processing"`
	ID           uuid.UUID         `json:"id"`
	PlanID       uuid.UUID         `json:"plan_id"`
	PlanVersion  int64             `json:"plan_version"`
	ProductID    int64             `json:"product_id"`
	VariantID    int64             `json:"variant_id"`
	Quantity     int64             `json:"quantity"`
	Address      map[string]string `json:"address"`
	Timezone     string            `json:"timezone"`
	Weeks        int32             `json:"weeks"`
	NextDueAt    *time.Time        `json:"next_due_at"`
	Status       string            `json:"status"`
	Version      int64             `json:"version"`
	BlockReason  string            `json:"block_reason"`
	UnitCap      int64             `json:"unit_cap"`
	TotalCap     int64             `json:"total_cap"`
	ShippingCap  int64             `json:"shipping_cap"`
	Currency     string            `json:"currency"`
	Orders       []string          `json:"orders"`
}

type PurchaseAction struct {
	AcceptRecurring bool              `json:"accept_recurring,omitempty"`
	QuoteDigest     string            `json:"quote_digest,omitempty" maxLength:"64"`
	Action          string            `json:"action" enum:"pause,cancel,skip,resume,address,frequency,authorize"`
	Version         int64             `json:"version" minimum:"1"`
	Date            string            `json:"date,omitempty" maxLength:"10"`
	Weeks           int32             `json:"weeks,omitempty"`
	Address         map[string]string `json:"address,omitempty"`
}

type PurchaseCard struct {
	Version         int64  `json:"version" minimum:"1"`
	PaymentMethod   string `json:"payment_method" maxLength:"200"`
	AcceptRecurring bool   `json:"accept_recurring"`
}

func (s *Service) Purchases(ctx context.Context, request Visit) (PurchaseContracts, error) {
	v, err := s.purchaseVisit(ctx, request)
	if err != nil {
		return PurchaseContracts{}, err
	}
	return s.contracts(ctx, v)
}

func (s *Service) contracts(ctx context.Context, v visit) (PurchaseContracts, error) {
	out := PurchaseContracts{Contracts: []PurchaseContract{}}
	q := sqlc.New(s.deps.DB)
	rows, err := q.CustomerPurchaseContracts(ctx, v.customer.ID)
	if err != nil {
		return out, err
	}
	if len(rows) > 0 {
		methods, err := s.providerMethods(ctx, q, v.store)
		if err != nil {
			return out, err
		}
		for _, method := range methods {
			key, _ := method.Config["publishable_key"].(string)
			if method.Component == "stripe" && strings.HasPrefix(key, "pk_test_") {
				out.StripeKey = key
				out.StripeAccount, _ = method.Config["stripe_account"].(string)
			}
		}
	}
	for _, r := range rows {
		c := r.CommercePurchaseContract
		x := PurchaseContract{Terms: r.Terms, AcceptedAt: r.AcceptedAt, Processing: r.Processing, ID: c.ID, PlanID: c.PlanID, PlanVersion: c.PlanVersion, ProductID: r.ProductID, VariantID: r.VariantID, Quantity: c.Quantity, Timezone: c.Timezone, Weeks: c.Weeks, Status: c.Status, Version: c.Version, BlockReason: c.BlockReason, UnitCap: r.UnitCap, TotalCap: r.TotalCap, ShippingCap: r.ShippingCap, Currency: r.Currency, Orders: r.Orders}
		x.SampleOrder = r.SampleOrder
		x.ProductTitle, x.VariantTitle, x.FirstPaid = r.ProductTitle, r.VariantTitle, r.FirstPaid
		x.PaymentOrder = r.PaymentOrder
		// A decline alone cannot authorize another payment. The ledger must
		// have released inventory and the original quote must still be valid.
		if r.RetryOrder != "" && out.StripeKey != "" {
			if checkout, err := uuid.Parse(r.LastCheckout); err == nil {
				payment, err := readPayment(ctx, q, checkout, "stripe")
				if err == nil && canRetryPurchase(payment, r.RetryOrder, payment.order.ReadAt.Time) {
					x.RetryOrder, x.RetryTotal = r.RetryOrder, r.LastTotal
				}
			}
		}
		if r.NoticeTotal >= 0 {
			x.NoticeTotal = &r.NoticeTotal
		}
		if c.NextDueAt.Valid {
			due := c.NextDueAt.Time.UTC()
			x.NextDueAt = &due
		}
		if err := json.Unmarshal(c.Address, &x.Address); err != nil {
			return out, err
		}
		out.Contracts = append(out.Contracts, x)
	}
	return out, nil
}

func (s *Service) ReplacePurchaseCard(ctx context.Context, request Visit, id uuid.UUID, in PurchaseCard) (PurchaseContracts, error) {
	v, err := s.purchaseVisit(ctx, request)
	if err != nil {
		return PurchaseContracts{}, err
	}
	if !in.AcceptRecurring || !purchaseCard.MatchString(in.PaymentMethod) || in.Version < 1 {
		return PurchaseContracts{}, errPurchaseInvalid
	}
	if s.deps.Payments == nil {
		return PurchaseContracts{}, errPurchaseUnavailable
	}
	// Refuse foreign and stale requests before contacting Payments. Payments
	// repeats ownership, generation and version checks after the provider call.
	allowed, err := sqlc.New(s.deps.DB).CanReplacePurchaseCard(ctx, sqlc.CanReplacePurchaseCardParams{ID: id, CustomerID: v.customer.ID, Version: in.Version})
	if err != nil {
		return PurchaseContracts{}, err
	}
	if !allowed {
		return PurchaseContracts{}, errPurchaseChanged
	}
	ctx, err = s.deps.Payments.WithShopper(ctx, v.store, v.Shopper.IP, v.Shopper.Challenge)
	if err != nil {
		return PurchaseContracts{}, errPayUnavailable
	}
	if err = s.deps.Payments.ReplaceCard(ctx, id, v.customer.ID, in.Version, in.PaymentMethod); err != nil {
		return PurchaseContracts{}, errPurchaseChanged
	}
	return s.contracts(ctx, v)
}

func customerCanResume(reason string) bool {
	switch reason {
	case "", "notice_failed", "notice_late", "notice_suppressed", "quote_changed", "cap_exceeded", "unavailable", "missed_window", "charging_stopped", "stock_available", "shortage", "payment_failed", "choose_new_date":
		return true
	}
	return false
}

func purchaseChange(c *sqlc.CommercePurchaseContract, in PurchaseAction, now time.Time) (string, error) {
	if c.Status == "cancelled" || in.Version != c.Version {
		return "", errPurchaseChanged
	}
	if in.Action == "cancel" {
		c.Status = "cancelled"
		c.NextDueAt = pgtype.Timestamptz{}
		return "cancelled", nil
	}
	if c.Status == "pending" {
		return "", errPurchaseChanged
	}
	if in.Action == "pause" && c.Status == "active" {
		c.Status = "paused"
		return "paused", nil
	}
	// Pausing and rescheduling cannot clear a price block. Only a new
	// authorization for the fresh quote may do that.
	if (c.BlockReason == "quote_changed" || c.BlockReason == "cap_exceeded") && in.Action != "authorize" {
		return "", errPurchaseChanged
	}
	if !customerCanResume(c.BlockReason) {
		return "", errPurchaseUnavailable
	}
	zone, err := purchaseZone(c.Timezone)
	if err != nil {
		return "", err
	}
	wall := time.Duration(c.LocalTime.Microseconds) * time.Microsecond
	if in.Action == "address" || in.Action == "authorize" && in.Address != nil {
		addr, err := purchaseAddress(in.Address)
		if err != nil {
			return "", err
		}
		c.Address, err = json.Marshal(addr)
		if err != nil {
			return "", err
		}
	}
	if in.Action == "frequency" || in.Action == "authorize" && in.Weeks != 0 {
		if in.Weeks != 4 && in.Weeks != 6 && in.Weeks != 8 {
			return "", errPurchaseInvalid
		}
		c.Weeks = in.Weeks
	}
	var kind string
	switch in.Action {
	case "skip":
		if c.Status != "active" || !c.NextDueAt.Valid || !c.NextDueAt.Time.After(now) {
			return "", errPurchaseChanged
		}
		y, m, d := c.NextDueAt.Time.In(zone).Date()
		date := time.Date(y, m, d, 0, 0, 0, 0, time.UTC).AddDate(0, 0, 7*int(c.Weeks))
		c.NextDueAt.Time = replenishment.Resolve(date.Add(wall), zone)
		return "skipped", nil
	case "address":
		kind = "address_changed"
		if in.Date == "" {
			if c.Status == "active" && (!c.NextDueAt.Valid || !c.NextDueAt.Time.After(now.Add(72*time.Hour))) {
				return "", errPurchaseInvalid
			}
			return kind, nil
		}
	case "frequency":
		kind = "frequency_changed"
	case "authorize":
		c.Status, c.BlockReason = "active", ""
		kind = "reauthorized"
	case "resume":
		if c.Status != "paused" && c.BlockReason == "" {
			return "", errPurchaseChanged
		}
		c.Status, c.BlockReason = "active", ""
		kind = "resumed"
	default:
		return "", errPurchaseInvalid
	}
	date, err := time.Parse(time.DateOnly, in.Date)
	if err != nil || date.Year() > 2100 {
		return "", errPurchaseInvalid
	}
	c.AnchorDate = pgtype.Date{Time: date, Valid: true}
	c.NextDueAt = pgtype.Timestamptz{Time: replenishment.Resolve(date.Add(wall), zone), Valid: true}
	if !c.NextDueAt.Time.After(now.Add(72 * time.Hour)) {
		return "", errPurchaseInvalid
	}
	return kind, nil
}

func requiresPurchaseConsent(a replenishment.Quote, cap sqlc.CommerceRecurringAuthorization, notice []byte) bool {
	if a.Unit > cap.UnitCap || a.Shipping > cap.ShippingCap || a.Total > cap.TotalCap {
		return true
	}
	if notice == nil {
		return false
	}
	var old replenishment.Quote
	return json.Unmarshal(notice, &old) != nil || a.Currency != old.Currency || a.Unit > old.Unit || a.Shipping > old.Shipping || a.Tax > old.Tax || a.Total > old.Total
}

func (s *Service) ChangePurchase(ctx context.Context, request Visit, id uuid.UUID, in PurchaseAction) (PurchaseContracts, error) {
	v, err := s.purchaseVisit(ctx, request)
	if err != nil {
		return PurchaseContracts{}, err
	}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockCustomerPurchase(ctx, sqlc.LockCustomerPurchaseParams{ID: id, CustomerID: v.customer.ID, Version: in.Version}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errPurchaseChanged
			}
			return err
		}
		r, err := q.PurchaseContext(ctx, id)
		if err != nil {
			return err
		}
		c := &r.CommercePurchaseContract
		if in.Action != "cancel" && in.Action != "pause" {
			if !r.FirstPaid {
				return errPurchaseChanged
			}
			busy, err := q.PurchaseInFlight(ctx, id)
			if err != nil {
				return err
			}
			if busy {
				return errPurchaseChanged
			}
		}
		kind, err := purchaseChange(c, in, r.DbNow.Time)
		if err != nil {
			return err
		}
		var renewed PurchaseQuote
		switch in.Action {
		case "authorize":
			if !in.AcceptRecurring || in.QuoteDigest == "" {
				return errPurchaseInvalid
			}
			renewed, err = authorizationQuote(ctx, q, r)
			if err != nil {
				return err
			}
			if renewed.QuoteDigest != in.QuoteDigest {
				return errPurchaseChanged
			}
			c.AuthorizationVersion++
		case "cancel":
			if err := q.RevokePurchase(ctx, id); err != nil {
				return err
			}
		case "resume", "frequency", "address":
			_, qt, err := contractPrice(ctx, q, r, uuid.New(), false)
			if err != nil {
				return errPurchaseUnavailable
			}
			notice, err := q.LastPurchaseNotice(ctx, sqlc.LastPurchaseNoticeParams{ContractID: id, AuthorizationVersion: c.AuthorizationVersion})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if requiresPurchaseConsent(purchaseAmounts(qt), r.CommerceRecurringAuthorization, notice) {
				return errPurchaseChanged
			}
		}
		if err := q.InvalidatePurchaseCycles(ctx, sqlc.InvalidatePurchaseCyclesParams{ContractID: id, BlockReason: kind}); err != nil {
			return err
		}
		if err := q.UpdateCustomerPurchase(ctx, sqlc.UpdateCustomerPurchaseParams{ID: id, AuthorizationVersion: c.AuthorizationVersion, Status: c.Status, AnchorDate: c.AnchorDate, Weeks: c.Weeks, Address: c.Address, NextDueAt: c.NextDueAt, BlockReason: c.BlockReason}); err != nil {
			return err
		}
		if in.Action == "authorize" {
			if err := q.RevokePurchase(ctx, id); err != nil {
				return err
			}
			if err := q.AuthorizePurchase(ctx, sqlc.AuthorizePurchaseParams{ContractID: id, Version: c.AuthorizationVersion, Terms: r.CommercePurchasePlanVersion.Terms, DisplayedTerms: renewed.Terms, Locale: r.CommerceRecurringAuthorization.Locale, UnitCap: renewed.Unit, ShippingCap: renewed.Shipping, TotalCap: renewed.Total}); err != nil {
				return err
			}
			ok, err := q.ReauthorizePurchase(ctx, sqlc.ReauthorizePurchaseParams{ContractID: id, AuthorizationVersion: c.AuthorizationVersion})
			if err != nil {
				return err
			}
			if !ok {
				return errPurchaseUnavailable
			}
		}
		return q.CustomerPurchaseEvent(ctx, sqlc.CustomerPurchaseEventParams{ContractID: id, Version: c.Version + 1, Kind: kind})
	})
	if err != nil {
		return PurchaseContracts{}, err
	}
	return s.contracts(ctx, v)
}

type PurchaseDate struct {
	Address map[string]string `json:"address,omitempty"`
	Weeks   int32             `json:"weeks,omitempty"`
	Version int64             `json:"version" minimum:"1"`
	Date    string            `json:"date" maxLength:"10"`
}

func authorizationQuote(ctx context.Context, q *sqlc.Queries, r sqlc.PurchaseContextRow) (PurchaseQuote, error) {
	c, p := r.CommercePurchaseContract, r.CommercePurchasePlanVersion
	_, qt, err := contractPrice(ctx, q, r, uuid.New(), false)
	if err != nil {
		return PurchaseQuote{}, errPurchaseUnavailable
	}
	// Reauthorize the original agreement in the language in which it
	// was accepted, even if the shopper has since switched storefronts.
	auth := r.CommerceRecurringAuthorization
	terms := auth.Terms
	if auth.DisplayedTerms.Valid {
		terms = auth.DisplayedTerms.String
	}
	a := PurchaseQuote{Quote: purchaseAmounts(qt), PlanID: c.PlanID, PlanVersion: c.PlanVersion, Quantity: c.Quantity, ShippingMethod: p.ShippingMethod, ShippingMethodName: qt.delivery.Title, Weeks: c.Weeks, DiscountBPS: p.DiscountBps, Terms: terms, NextDueAt: c.NextDueAt.Time.UTC()}
	raw, err := json.Marshal([]any{r.StoreID, c.CustomerID, c.ID, c.Version, c.AuthorizationVersion, c.Address, auth.Locale, auth.Terms, a})
	if err != nil {
		return PurchaseQuote{}, err
	}
	a.QuoteDigest = digest(string(raw))
	return a, nil
}

func (s *Service) QuotePurchaseChange(ctx context.Context, request Visit, id uuid.UUID, in PurchaseDate) (PurchaseQuote, error) {
	v, err := s.purchaseVisit(ctx, request)
	if err != nil {
		return PurchaseQuote{}, err
	}
	q := sqlc.New(s.deps.DB)
	r, err := q.PurchaseContext(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && r.CommercePurchaseContract.CustomerID != v.customer.ID {
		return PurchaseQuote{}, errPurchaseChanged
	}
	if err != nil {
		return PurchaseQuote{}, err
	}
	if !r.FirstPaid {
		return PurchaseQuote{}, errPurchaseChanged
	}
	if _, err := purchaseChange(&r.CommercePurchaseContract, PurchaseAction{Action: "authorize", Version: in.Version, Date: in.Date, Address: in.Address, Weeks: in.Weeks}, r.DbNow.Time); err != nil {
		return PurchaseQuote{}, err
	}
	return authorizationQuote(ctx, q, r)
}
