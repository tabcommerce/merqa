package cart

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/commerce/replenishment"
	ledger "tabcommerce.io/domain/payments"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

var (
	errPurchaseUnavailable = &storeapi.CheckoutError{Status: 409, Code: "purchase_unavailable", Message: "This purchase plan is unavailable for this item or delivery address."}
	errPurchaseChanged     = &storeapi.CheckoutError{Status: 409, Code: "purchase_changed", Message: "Review the current purchase details and confirm again."}
	errPurchaseInvalid     = &storeapi.CheckoutError{Status: 422, Code: "invalid_purchase", Message: "Check your purchase details and recurring payment consent."}
)

type PurchasePlan struct {
	OneTimeUnit    int64     `json:"one_time_unit"`
	Unit           int64     `json:"unit"`
	Subtotal       int64     `json:"subtotal"`
	VariantTitle   string    `json:"variant_title,omitempty"`
	Image          string    `json:"image,omitempty"`
	ProductTitle   string    `json:"product_title"`
	ID             uuid.UUID `json:"id"`
	Version        int64     `json:"version"`
	ProductID      int64     `json:"product_id"`
	VariantID      int64     `json:"variant_id"`
	Currency       string    `json:"currency"`
	Weeks          int32     `json:"weeks"`
	DiscountBPS    int32     `json:"discount_bps"`
	ShippingMethod string    `json:"shipping_method"`
	Terms          string    `json:"terms"`
}

func purchasePlan(p sqlc.CommercePurchasePlan, v sqlc.CommercePurchasePlanVersion, locale string) PurchasePlan {
	// An exact language match is required for merchant-entered terms. A
	// contract never uses another region's translation of this agreement.
	terms := v.Terms
	var translations map[string]string
	if locale != "" && json.Unmarshal(v.TermsTranslations, &translations) == nil && strings.TrimSpace(translations[locale]) != "" {
		terms = translations[locale]
	}
	return PurchasePlan{ID: p.ID, Version: v.Version, ProductID: p.ProductID, VariantID: p.VariantID.Int64, Currency: p.Currency, Weeks: v.Weeks, DiscountBPS: v.DiscountBps, ShippingMethod: v.ShippingMethod, Terms: terms}
}

// Take the better public or contracted price. Promotions, gifts and coupons
// never stack on this isolated selection.
func purchaseUnit(regular, public, bps int64) int64 {
	if regular <= 0 || regular > 1_000_000_000 || public <= 0 || bps < 0 || bps >= 10000 {
		return 0
	}
	return min(public, (regular*(10000-bps)+5000)/10000)
}

func purchaseAddress(a map[string]string) (map[string]any, error) {
	out := map[string]any{}
	for k, v := range a {
		switch k {
		case "first_name", "last_name", "company", "address_1", "address_2", "city", "state", "country", "postcode", "phone":
		default:
			return nil, errPurchaseInvalid
		}
		if len(v) > 255 || strings.ContainsRune(v, 0) {
			return nil, errPurchaseInvalid
		}
		out[k] = strings.TrimSpace(v)
	}
	out["country"] = strings.ToUpper(address(out, "country"))
	if len(addressErrors("shipping_address", out, false)) != 0 {
		return nil, errPurchaseInvalid
	}
	return out, nil
}

func purchasePrice(ctx context.Context, q *sqlc.Queries, v visit, plan PurchasePlan, quantity int64, addr, billTo map[string]string, now time.Time, checkout uuid.UUID, lock bool) (*quote, error) {
	shipping, err := purchaseAddress(addr)
	if err != nil || !slices.Contains(markets.Countries(v.sel), address(shipping, "country")) || quantity <= 0 || quantity > maxQuantity {
		return nil, errPurchaseInvalid
	}
	billing := maps.Clone(shipping)
	if billTo != nil {
		billing, err = purchaseAddress(billTo)
		if err != nil {
			return nil, err
		}
	}
	billing["email"] = v.customer.Email
	if len(addressErrors("billing_address", billing, true)) != 0 {
		return nil, errPurchaseInvalid
	}
	id := cmp.Or(plan.VariantID, plan.ProductID)
	state := selection{Lines: []line{{Key: lineKey(id, nil), ID: id, Quantity: quantity}}, Billing: billing, Shipping: shipping, Method: plan.ShippingMethod}
	qt, err := price(ctx, q, quoteInput{store: v.store, sel: v.sel, state: state, customer: v.customer, checkout: checkout, lockStock: lock, now: now, purchase: &plan})
	if errors.Is(err, ErrStockUnassigned) {
		return nil, replenishment.ErrStock
	}
	if err != nil {
		return nil, err
	}
	if err := validatePurchaseQuote(qt, plan, quantity); err != nil {
		return nil, err
	}
	return qt, nil
}

// A normal cart may adjust stock, split shipments or select another rate.
// A standing authorization only covers the exact original selection.
func validatePurchaseQuote(qt *quote, plan PurchasePlan, quantity int64) error {
	key := lineKey(cmp.Or(plan.VariantID, plan.ProductID), nil)
	if code := qt.refused[key]; code == "out_of_stock" || code == "insufficient_stock" || len(qt.lines) == 1 && !qt.routed {
		return replenishment.ErrStock
	}
	if len(qt.lines) != 1 || len(qt.refused) != 0 || len(qt.promos) != 0 || len(qt.problems) != 0 || len(qt.plan) != 1 || qt.total <= 0 || qt.market.Money.Currency != plan.Currency {
		return errPurchaseUnavailable
	}
	if qt.delivery == nil || len(qt.delivery.PickupCarriers) != 0 || qt.state.Method != plan.ShippingMethod || shippingMethod+strconv.FormatInt(qt.delivery.OptionID, 10) != plan.ShippingMethod {
		return errPurchaseUnavailable
	}
	l := qt.lines[0]
	if l.row.ProductID != plan.ProductID || l.row.VariantID != plan.VariantID || l.Quantity != quantity || l.owner <= 0 || l.row.Virtual || l.row.BackordersAllowed() {
		return errPurchaseUnavailable
	}
	shipment := qt.plan[0]
	if shipment.LocationID <= 0 || len(shipment.Lines) != 1 || shipment.Lines[0].OwnerID != l.owner || shipment.Lines[0].Quantity != quantity || shipment.Lines[0].Backorder {
		return errPurchaseUnavailable
	}
	return nil
}

func purchaseAmounts(qt *quote) replenishment.Quote {
	return replenishment.Quote{Unit: qt.lines[0].unit, Shipping: qt.delivery.CostMinor, Tax: qt.tax, Total: qt.total, Currency: qt.market.Money.Currency}
}

func testGrant(ctx context.Context, q *sqlc.Queries, checkout uuid.UUID) (sessionGrant, error) {
	raw, err := q.CheckoutSessionPayment(ctx, sqlc.CheckoutSessionPaymentParams{CheckoutID: checkout, Provider: "stripe"})
	if err != nil {
		return sessionGrant{}, err
	}
	var p sessionPayment
	if json.Unmarshal(raw, &p) != nil || p.Grant == nil || p.Grant.Provider != "stripe" || p.Grant.Mode != "test" || p.Grant.Generation < 1 {
		return sessionGrant{}, errPurchaseUnavailable
	}
	return *p.Grant, nil
}

func (s *Service) placePurchase(ctx context.Context, tx pgx.Tx, v visit, checkout uuid.UUID, qt *quote) (int64, error) {
	v.Tracking = nil
	o, err := s.place(ctx, tx, v, checkout, qt, storeapi.PaymentMethod{ID: "merqa_stripe", Title: onlineTitles["stripe"]})
	if err != nil {
		return 0, err
	}
	return o.id, platformevents.QueueProviderOrder(ctx, tx, o.id)
}

// A renewal and an address change both use the original market, language and
// immutable terms. The current plan's enrollment setting only affects new sales.
func contractPrice(ctx context.Context, q *sqlc.Queries, r sqlc.PurchaseContextRow, checkout uuid.UUID, lock bool) (visit, *quote, error) {
	c, p, a := r.CommercePurchaseContract, r.CommercePurchasePlan, r.CommerceRecurringAuthorization
	var out visit
	if p.Frozen || a.RevokedAt.Valid || r.Email == "" || a.Terms != r.CommercePurchasePlanVersion.Terms {
		return out, nil, replenishment.ErrUnavailable
	}
	raw, err := q.CatalogStock().NativeMarkets(ctx)
	if err != nil {
		return out, nil, err
	}
	d, err := markets.BuildDirectory(raw.Markets)
	if err != nil {
		return out, nil, err
	}
	market, locale := p.MarketID, a.Locale
	if market == "default" && len(d.Markets) == 0 {
		market, locale = "", ""
	}
	sel, ok := markets.Find(d, market, locale)
	if !ok {
		return out, nil, replenishment.ErrUnavailable
	}
	out = visit{store: r.StoreID, customer: Customer{ID: c.CustomerID, Email: r.Email}, sel: sel}
	var addr map[string]string
	if json.Unmarshal(c.Address, &addr) != nil {
		return out, nil, replenishment.ErrUnavailable
	}
	qt, err := purchasePrice(ctx, q, out, purchasePlan(p, r.CommercePurchasePlanVersion, a.Locale), c.Quantity, addr, nil, r.DbNow.Time, checkout, lock)
	if errors.Is(err, errPurchaseUnavailable) || errors.Is(err, errPurchaseInvalid) || errors.Is(err, ErrMarket) {
		err = replenishment.ErrUnavailable
	}
	return out, qt, err
}

// Renewal shares the native checkout path without a browser cart, HTTP
// request, or provider call. The worker owns the cycle lock and final checks.
func Renewal(ctx context.Context, tx pgx.Tx, contract uuid.UUID, cycle int32, place bool) (replenishment.Result, error) {
	var result replenishment.Result
	q := sqlc.New(tx)
	r, err := q.PurchaseContext(ctx, contract)
	if err != nil {
		return result, err
	}
	if r.SampleOrder || cycle < 2 || !r.FirstPaid || r.CommercePurchaseContract.Status != "active" {
		return result, replenishment.ErrUnavailable
	}
	checkout := uuid.New()
	v, qt, err := contractPrice(ctx, q, r, checkout, place)
	if err != nil {
		return result, err
	}
	result.Quote = purchaseAmounts(qt)
	if !place {
		return result, nil
	}
	g, err := testGrant(ctx, q, checkout)
	if errors.Is(err, errPurchaseUnavailable) {
		return result, replenishment.ErrUnavailable
	}
	if err != nil {
		return result, err
	}
	s := New(Deps{Now: func() time.Time { return r.DbNow.Time }})
	result.Order, err = s.placePurchase(ctx, tx, v, checkout, qt)
	if err != nil {
		return result, err
	}
	o, err := q.CheckoutPayable(ctx, checkout)
	if err != nil {
		return result, err
	}
	n := strconv.Itoa(int(cycle))
	result.Checkout = checkout
	result.Intent, err = newIntent(v.store, checkout, o, g, 1, "merqa_stripe", ledger.CheckoutTenderDigest("recurring:"+contract.String()+":"+n))
	if errors.Is(err, errPayUnavailable) {
		return result, replenishment.ErrUnavailable
	}
	if err != nil {
		return result, err
	}
	result.Intent.Change = uuid.NewSHA1(contract, []byte("replenishment/"+n))
	result.Intent.Prepare = uuid.New()
	return result, nil
}
