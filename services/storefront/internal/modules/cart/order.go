package cart

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/domain/downloads"
	policy "tabcommerce.io/domain/storefront"
	"tabcommerce.io/platform/db"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/orders"
	"tabcommerce.io/storefront/internal/modules/sessions"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

// guestWindow is how long a guest order opens with its key alone; later the
// shopper also types the order's email.
const guestWindow = 24 * time.Hour

var errNoOrder = &storeapi.Error{Status: 404, Code: "no_order", Message: "Order not found."}

type placed struct {
	id                 int64
	number, key, state string
	// paid says the order was paid as it was placed (a free order, the test payment).
	paid bool
}

// numeric is n scaled down by places decimal places.
func numeric(n int64, places int) pgtype.Numeric {
	return pgtype.Numeric{Int: big.NewInt(n), Exp: int32(-places), Valid: true}
}

// decimal writes n scaled down by places decimal places ("12.340000").
func decimal(n int64, places int) string {
	return new(big.Rat).SetFrac(big.NewInt(n), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(places)), nil)).FloatString(places)
}

func text(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }

func orderKey() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return "order_" + hex.EncodeToString(raw), nil
}

var errDiscountUnavailable = &storeapi.Error{Status: 409, Code: "discount_unavailable", Message: "This discount is no longer available."}

// The successful counter update holds the rule's row through commit. The
// following customer count therefore observes every preceding committed claim.
func claimDiscount(ctx context.Context, tx pgx.Tx, order, rule int64, revision int32, code int64) error {
	q := sqlc.New(tx)
	inserted, err := q.InsertDiscountClaim(ctx, sqlc.InsertDiscountClaimParams{OrderID: order, DiscountID: rule, CodeID: code})
	if err != nil {
		return err
	}
	if inserted == 0 {
		same, err := q.DiscountClaimMatches(ctx, sqlc.DiscountClaimMatchesParams{DiscountID: rule, OrderID: order, CodeID: code})
		if err != nil {
			return err
		}
		if !same {
			return errDiscountUnavailable
		}
		return nil
	}
	if err = q.EnsureDiscountUsage(ctx, rule); err != nil {
		return err
	}
	n, err := q.IncrementDiscountUsage(ctx, sqlc.IncrementDiscountUsageParams{DiscountID: rule, Revision: revision})
	if err != nil {
		return err
	}
	if n != 1 {
		return errDiscountUnavailable
	}
	over, err := q.DiscountCustomerOverLimit(ctx, sqlc.DiscountCustomerOverLimitParams{DiscountID: rule, OrderID: order})
	if err != nil {
		return err
	}
	if over {
		return errDiscountUnavailable
	}
	return nil
}

type stockUnit struct {
	Owner    int64 `json:"owner_id"`
	Location int64 `json:"location_id"`
	Quantity int64 `json:"quantity"`
}

// place writes the order of a priced cart inside the caller's transaction.
// The stock decrement is conditional: a balance that no longer covers its
// units refuses the order, and the caller's rollback undoes everything. An
// order a provider is to be paid for is written pending and decrements nothing.
func (s *Service) place(ctx context.Context, tx pgx.Tx, v visit, checkout uuid.UUID, qt *quote, method storeapi.PaymentMethod) (placed, error) {
	q := sqlc.New(tx)
	now := s.now()
	minorPlaces, microPlaces := qt.decimals, qt.decimals+6

	// What each balance gives up, one entry per balance; backordered units take nothing.
	var wanted []stockUnit
	deducted := map[string]int64{}
	for _, shipment := range qt.plan {
		for _, l := range shipment.Lines {
			if l.Backorder {
				continue
			}
			if shipment.LocationID <= 0 {
				return placed{}, errOutOfStock
			}
			i := slices.IndexFunc(wanted, func(u stockUnit) bool { return u.Owner == l.OwnerID && u.Location == shipment.LocationID })
			if i < 0 {
				wanted = append(wanted, stockUnit{Owner: l.OwnerID, Location: shipment.LocationID})
				i = len(wanted) - 1
			}
			wanted[i].Quantity += l.Quantity
			deducted[l.Key] += l.Quantity
		}
	}
	// Company terms allocate inventory on placement, including when the
	// deposit is paid by card. Other provider payments reserve it later.
	review := qt.purchase != nil && qt.purchase.Review
	unpaid := review || online[method.ID] != "" && qt.total > 0 && qt.deposit == nil
	if unpaid {
		clear(deducted)
	}
	var moves []orders.Movement
	if len(wanted) > 0 && !unpaid {
		raw, err := json.Marshal(wanted)
		if err != nil {
			return placed{}, err
		}
		rows, err := q.DecrementStock(ctx, raw)
		if platformdb.Raised(err, "named stock belongs to an active checkout") {
			return placed{}, errOutOfStock
		}
		if err != nil {
			return placed{}, err
		}
		if len(rows) != len(wanted) {
			return placed{}, errOutOfStock
		}
		for _, r := range rows {
			moves = append(moves, orders.Movement{Owner: r.OwnerID, Location: r.LocationID, Before: r.BeforeBalance, After: r.AfterBalance, Delta: r.AfterBalance - r.BeforeBalance})
		}
	}

	out := placed{state: "processing"}
	funds, paidAt := "unpaid", pgtype.Timestamptz{}
	switch {
	case review:
		out.state = "checkout-draft"
	case (method.ID == "company_terms" || qt.deposit != nil) && qt.total > 0:
		out.state = "pending"
	case qt.total == 0 || method.ID == "merqa_test":
		funds, paidAt, out.paid = "paid", pgtype.Timestamptz{Time: now, Valid: true}, true
	case method.ID == "bacs" || method.ID == "cheque":
		out.state = "on-hold"
	case unpaid:
		out.state = "pending"
	}
	stockState := "none"
	if len(wanted) > 0 && !unpaid {
		stockState = "reduced"
	}
	var err error
	if out.key, err = orderKey(); err != nil {
		return placed{}, err
	}
	billing, err := json.Marshal(qt.state.Billing)
	if err != nil {
		return placed{}, err
	}
	shippingAddress := qt.state.Shipping
	if !qt.needsShipping {
		shippingAddress = map[string]any{}
	}
	var pickupJSON []byte
	if p := qt.state.Point; p != nil {
		pickupJSON, shippingAddress, err = p.order(shippingAddress, qt.state.Billing)
		if err != nil {
			return placed{}, err
		}
	}
	shippingJSON, err := json.Marshal(shippingAddress)
	if err != nil {
		return placed{}, err
	}
	var subtotal, discount, discountTax int64 // millionths of a minor unit
	type orderLine struct {
		Customization []customization `json:"customization,omitempty"`
		Position      int             `json:"position"`
		ProductID     int64           `json:"product_id"`
		VariantID     int64           `json:"variant_id"`
		OwnerID       int64           `json:"owner_id"`
		Title         string          `json:"title"`
		VariantTitle  string          `json:"variant_title"`
		SKU           string          `json:"sku"`
		ImageURL      string          `json:"image_url"`
		Quantity      int64           `json:"quantity"`
		Virtual       bool            `json:"virtual"`
		Backorders    string          `json:"backorders"`
		UnitPrice     string          `json:"unit_price"`
		SubtotalNet   string          `json:"subtotal_net"`
		TotalNet      string          `json:"total_net"`
		SubtotalTax   string          `json:"subtotal_tax"`
		TotalTax      string          `json:"total_tax"`
		TaxesByRate   json.RawMessage `json:"taxes_by_rate"`
		DeductedQty   int64           `json:"deducted_qty"`
	}
	type rateTax struct {
		RateID   int64  `json:"rate_id"`
		Name     string `json:"name"`
		Subtotal string `json:"subtotal"`
		Total    string `json:"total"`
	}
	lines := make([]orderLine, 0, len(qt.lines))
	for i, p := range qt.lines {
		a := qt.amounts.Lines[i]
		var subtotalTax, totalTax int64
		taxes := []rateTax{}
		for _, r := range a.Rates {
			subtotalTax += r.Subtotal
			totalTax += r.Total
			taxes = append(taxes, rateTax{RateID: r.ID, Name: qt.taxNames[r.ID], Subtotal: decimal(r.Subtotal, microPlaces), Total: decimal(r.Total, microPlaces)})
		}
		byRate, err := json.Marshal(taxes)
		if err != nil {
			return placed{}, err
		}
		variant := p.row.VariantTitle
		if p.row.VariantID != 0 {
			var parts []string
			for _, c := range commerceread.Choices(p.row.OptionValues, p.row.Options) {
				parts = append(parts, c.Value)
			}
			if len(parts) > 0 {
				variant = strings.Join(parts, " / ")
			}
		}
		unit := p.unit
		if p.giftRule != 0 {
			unit = 0
		}
		lines = append(lines, orderLine{Customization: p.custom, Position: i, ProductID: p.row.ProductID, VariantID: p.row.VariantID, OwnerID: p.owner, Title: p.row.Title, VariantTitle: variant, SKU: p.row.Sku,
			ImageURL: commerceread.ImageSrc(p.row.Images, p.row.VariantImage), Quantity: p.Quantity, Virtual: p.row.Virtual, Backorders: p.row.Backorders,
			UnitPrice: decimal(unit, minorPlaces), SubtotalNet: decimal(a.Subtotal, microPlaces), TotalNet: decimal(a.Total, microPlaces),
			SubtotalTax: decimal(subtotalTax, microPlaces), TotalTax: decimal(totalTax, microPlaces), TaxesByRate: byRate, DeductedQty: deducted[p.Key]})
		subtotal += a.Subtotal
		discount += a.Subtotal - a.Total
		discountTax += subtotalTax - totalTax
	}
	var shippingTotal, shippingTax int64
	if qt.delivery != nil {
		shippingTotal, shippingTax = qt.delivery.CostMinor, qt.delivery.TaxMinor
	}
	customer := pgtype.Int8{Int64: v.customer.ID, Valid: v.customer.ID > 0}
	var marketingUntil pgtype.Timestamptz
	var analytics bool
	if v.Tracking != nil {
		now := s.now()
		permission := policy.ReadConsent(v.Tracking, v.store.String(), v.sel.ConsentRequired(), v.Secure, now)
		analytics = permission.Analytics
		if permission.Marketing {
			until := now.Add(180 * 24 * time.Hour)
			if permission.Expires > 0 {
				until = time.Unix(permission.Expires, 0)
			}
			marketingUntil = pgtype.Timestamptz{Time: until, Valid: true}
		}
	}
	pair := pricing.MoneyPair{Currency: qt.market.Money.Currency, Decimals: qt.decimals, ShopCurrency: qt.shop.Currency, ShopDecimals: int(qt.shop.PriceDecimals), Rate: qt.market.Money.Rate}
	shopTotal, err := pair.RefundMinor(0, qt.total)
	if err != nil {
		return placed{}, err
	}
	out.id, err = q.InsertOrder(ctx, sqlc.InsertOrderParams{ShopCurrency: pair.ShopCurrency, ShopPriceDecimals: int16(pair.ShopDecimals), ShopTotalMinor: shopTotal, BusinessPurchase: qt.purchase.Encode(), CheckoutMarketingUntil: marketingUntil, OrderKey: text(out.key), CheckoutID: checkout, CustomerID: customer, OrderState: text(out.state),
		FundsState: text(funds), StockState: text(stockState), MarketID: text(qt.market.ID), Locale: text(v.sel.Locale), Currency: text(qt.market.Money.Currency),
		PriceDecimals: int16(qt.decimals), ExchangeRate: text(qt.market.Money.Rate), PricesIncludeTax: qt.displayInclusive, PaymentMethod: text(method.ID),
		PaymentMethodTitle: text(method.Title), BillingAddress: billing, ShippingAddress: shippingJSON, PickupPoint: pickupJSON, SubtotalAmount: numeric(subtotal, microPlaces),
		DiscountTotal: numeric(discount, microPlaces), DiscountTax: numeric(discountTax, microPlaces), ShippingTotal: numeric(shippingTotal, minorPlaces),
		ShippingTax: numeric(shippingTax, minorPlaces), TaxTotal: numeric(qt.tax, minorPlaces), TotalAmount: numeric(qt.total, minorPlaces),
		CustomerNote: text(qt.state.Note), PaidAt: paidAt})
	if err != nil {
		return placed{}, err
	}
	if _, preview := sites.CurrentPreview(ctx); analytics && !preview && !review {
		if session, ok := sessions.CheckoutVisit(v.Tracking, v.Shopper.UserAgent, v.Country, s.now()); ok {
			session.OrderID = out.id
			if err := q.SaveCheckoutVisit(ctx, session); err != nil {
				return placed{}, err
			}
		}
	}
	out.number = strconv.FormatInt(out.id, 10)
	if err := q.SetOrderNumber(ctx, out.id); err != nil {
		return placed{}, err
	}
	rawLines, err := json.Marshal(lines)
	if err != nil {
		return placed{}, err
	}
	lineIDs, err := q.InsertOrderLines(ctx, sqlc.InsertOrderLinesParams{OrderID: out.id, Lines: rawLines})
	if err != nil {
		return placed{}, err
	}
	if len(lineIDs) != len(lines) {
		return placed{}, errors.New("cart: the order's lines were not all written")
	}
	if err := downloads.Snapshot(ctx, tx, out.id, qt.acceptedText); err != nil {
		return placed{}, err
	}
	slices.Sort(lineIDs)
	lineOf := map[string]int64{}
	for i, p := range qt.lines {
		lineOf[p.Key] = lineIDs[i]
	}

	if qt.delivery != nil {
		type shipmentRecord struct {
			LocationID int64  `json:"location_id"`
			RateID     string `json:"rate_id"`
			Price      string `json:"price"`
			Included   bool   `json:"included"`
			Items      []struct {
				LineID   int64 `json:"line_id"`
				Quantity int64 `json:"quantity"`
			} `json:"items"`
		}
		shipments := []shipmentRecord{}
		for _, sh := range qt.delivery.Shipments {
			record := shipmentRecord{LocationID: sh.LocationID, RateID: sh.RateID, Price: decimal(sh.PriceMinor, minorPlaces), Included: sh.Included}
			for _, l := range sh.Lines {
				record.Items = append(record.Items, struct {
					LineID   int64 `json:"line_id"`
					Quantity int64 `json:"quantity"`
				}{lineOf[l.Key], l.Quantity})
			}
			shipments = append(shipments, record)
		}
		taxes := map[string]string{}
		for id, n := range qt.delivery.TaxByRate {
			taxes[strconv.FormatInt(id, 10)] = decimal(n, minorPlaces)
		}
		raw, err := json.Marshal([]map[string]any{{"rate_id": shippingMethod + strconv.FormatInt(qt.delivery.OptionID, 10), "method_title": qt.delivery.Title,
			"amount": decimal(shippingTotal, minorPlaces), "tax": decimal(shippingTax, minorPlaces), "taxes_by_rate": taxes, "shipments": shipments}})
		if err != nil {
			return placed{}, err
		}
		if err := q.InsertOrderShippingLines(ctx, sqlc.InsertOrderShippingLinesParams{OrderID: out.id, Lines: raw}); err != nil {
			return placed{}, err
		}
	}

	if len(qt.promos) > 0 {
		claims := slices.Clone(qt.promos)
		slices.SortFunc(claims, func(a, b granted) int { return cmp.Compare(a.rule.ID, b.rule.ID) })
		for _, p := range claims {
			if err := claimDiscount(ctx, tx, out.id, p.rule.ID, p.revision, p.codeID); err != nil {
				return placed{}, err
			}
		}
		type ledgerEntry struct {
			pricing.OrderDiscountAllocation
			Occupied int64 `json:"occupied_quantity"`
			Gift     bool  `json:"is_gift"`
		}
		var allocations []ledgerEntry
		discounts := make([]map[string]any, 0, len(qt.promos))
		for i, p := range qt.promos {
			for line, n := range p.offer.LineMinor {
				var occupied int64
				if line < len(p.occupied) {
					occupied = p.occupied[line]
				}
				gift := qt.lines[line].giftRule == p.rule.ID
				if n > 0 || occupied > 0 || gift {
					allocations = append(allocations, ledgerEntry{pricing.OrderDiscountAllocation{RuleID: p.rule.ID, LineID: lineIDs[line], AmountMinor: n}, occupied, gift})
				}
			}
			// Each discount is recorded before tax with its own tax, merchandise and delivery together,
			// whichever basis prices are entered or shown in.
			amount, tax := p.net+p.deliveryNet, max(p.gross-p.net, 0)+p.deliveryTax
			code := p.rule.Code
			if p.rule.Method != "code" {
				code = ""
			}
			discounts = append(discounts, map[string]any{"position": i, "rule_id": p.version, "code": code, "title": p.rule.Title,
				"discount_amount": decimal(amount, minorPlaces), "discount_tax": decimal(tax, minorPlaces)})
		}
		if len(allocations) > 0 {
			data, err := json.Marshal(allocations)
			if err != nil {
				return placed{}, err
			}
			if err = q.InsertDiscountAllocations(ctx, data); err != nil {
				return placed{}, err
			}
		}
		raw, err := json.Marshal(discounts)
		if err != nil {
			return placed{}, err
		}
		if err := q.InsertOrderDiscounts(ctx, sqlc.InsertOrderDiscountsParams{OrderID: out.id, Discounts: raw}); err != nil {
			return placed{}, err
		}
	}

	if len(qt.shortfalls) > 0 {
		body, err := json.Marshal(qt.shortfalls)
		if err != nil {
			return placed{}, err
		}
		missing := make(map[string]string, len(qt.shortfalls))
		for discount, quantity := range qt.shortfalls {
			missing[strconv.FormatInt(discount, 10)] = strconv.FormatInt(quantity, 10)
		}
		params, err := json.Marshal(missing)
		if err != nil {
			return placed{}, err
		}
		if err = q.InsertOrderEvent(ctx, sqlc.InsertOrderEventParams{OrderID: out.id, Body: string(body), Kind: "gift_shortfalls", Params: params, EventKey: "discount-gift-shortfalls"}); err != nil {
			return placed{}, err
		}
	}
	// The fulfilment plan: where each line's units ship from. Untracked lines have no location yet.
	type planned struct {
		Position   int   `json:"position"`
		LineID     int64 `json:"line_id"`
		OwnerID    int64 `json:"owner_id"`
		LocationID int64 `json:"location_id"`
		Quantity   int64 `json:"quantity"`
		Backorder  bool  `json:"backorder"`
	}
	plan := make([]planned, 0, len(qt.lines))
	for _, shipment := range qt.plan {
		for _, l := range shipment.Lines {
			plan = append(plan, planned{Position: len(plan), LineID: lineOf[l.Key], OwnerID: l.OwnerID, LocationID: shipment.LocationID, Quantity: l.Quantity, Backorder: l.Backorder})
		}
	}
	for _, p := range qt.lines {
		if p.owner == 0 && !p.row.Virtual {
			plan = append(plan, planned{Position: len(plan), LineID: lineOf[p.Key], Quantity: p.Quantity})
		}
	}
	rawPlan, err := json.Marshal(plan)
	if err != nil {
		return placed{}, err
	}
	if err := q.InsertOrderFulfillmentPlan(ctx, sqlc.InsertOrderFulfillmentPlanParams{OrderID: out.id, Plan: rawPlan}); err != nil {
		return placed{}, err
	}
	if review {
		return out, nil
	}
	if err := orders.Record(ctx, tx, v.store, "order_placed", out.id, moves); err != nil {
		return placed{}, err
	}
	if err := q.InsertOrderEvent(ctx, sqlc.InsertOrderEventParams{OrderID: out.id, CustomerVisible: true, Body: "Order placed.", Kind: "order_placed", EventKey: "placed"}); err != nil {
		return placed{}, err
	}
	return out, nil
}

func orderStatus(o *orders.Order, prefix string) *Order {
	return &Order{ID: strconv.FormatInt(o.ID, 10), Number: o.Number, Status: o.OrderState, Total: orders.Minor(o.TotalAmount, int(o.PriceDecimals)), Currency: o.Currency,
		NeedsPayment: o.NeedsPayment(), ReceivedURL: receivedURL(prefix, o.OrderKey)}
}

// access is what the holder of an order's key may see: "order", or what they
// must do first ("verify_email", "login_required").
func access(o *orders.Order, customer Customer, email string, now time.Time) string {
	switch {
	case customer.ID > 0 && o.CustomerID == customer.ID:
		return "order"
	case o.AwaitingCompanyPayment() && o.CustomerID > 0:
		return "login_required"
	case email != "" && strings.EqualFold(strings.TrimSpace(email), o.Email()):
		return "order"
	case o.CustomerID > 0 && !o.GuestCheckout:
		return "login_required"
	case now.Sub(o.CreatedAt) < guestWindow:
		return "order"
	}
	return "verify_email"
}

func (s *Service) order(ctx context.Context, store uuid.UUID, id int64, key string) (*orders.Order, error) {
	if key == "" {
		return nil, errNoOrder
	}
	o, err := orders.Read(ctx, sqlc.New(s.deps.DB), store, id, key)
	if errors.Is(err, orders.ErrNotFound) {
		return nil, errNoOrder
	}
	return o, err
}

// OrderReceived is the order-received page's order for the holder of its key.
// A missing order or a wrong key is a 404 *storeapi.Error with code no_order.
func (s *Service) OrderReceived(ctx context.Context, store uuid.UUID, customer Customer, sel markets.Selection, id int64, key, email string) (*storeapi.OrderReceived, error) {
	o, err := s.order(ctx, store, id, key)
	if err != nil {
		return nil, err
	}
	out := &storeapi.OrderReceived{State: access(o, customer, email, s.now()), Failed: o.OrderState == "failed"}
	if out.State == "order" {
		if err := o.Translate(ctx, s.deps.DB, sel); err != nil {
			return nil, err
		}
		received := o.Received(sel.Locale)
		received.ConfirmationSent, err = sqlc.New(s.deps.DB).OrderConfirmationSent(ctx, o.ID)
		if err != nil {
			return nil, err
		}
		out.Order = &received
	}
	return out, nil
}

// OrderPay is what the pay page of an existing order may show: pay, paid, awaiting_payment, verify_email or login_required.
func (s *Service) OrderPay(ctx context.Context, store uuid.UUID, customer Customer, sel markets.Selection, id int64, key, email string) (*storeapi.OrderPay, error) {
	o, err := s.order(ctx, store, id, key)
	if err != nil {
		return nil, err
	}
	out := &storeapi.OrderPay{State: access(o, customer, email, s.now()), Failed: o.OrderState == "failed", PaymentMethods: []storeapi.PaymentMethod{},
		AdditionalFields: map[string]any{}, BillingAdditional: map[string]any{}}
	if out.State != "order" {
		return out, nil
	}
	if !o.NeedsPayment() {
		out.State = "paid"
		if o.AwaitingCompanyPayment() {
			out.State = "awaiting_payment"
		}
		return out, nil
	}
	// Only the original card attempt may settle a purchase cycle.
	purchase, err := sqlc.New(s.deps.DB).IsPurchaseOrder(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	if purchase {
		out.State = "awaiting_payment"
		return out, nil
	}
	out.State = "pay"
	if err := o.Translate(ctx, s.deps.DB, sel); err != nil {
		return nil, err
	}
	received := o.Received(sel.Locale)
	out.Order, out.BillingEmail = &received, o.Email()
	out.PaymentPart, out.AmountDue = o.CompanyDue()
	if _, n := orderDelivery(o); n != nil {
		out.Acknowledgements = []storeapi.CheckoutAcknowledgement{*n}
	}
	methods, err := s.orderMethods(ctx, sqlc.New(s.deps.DB), store, o)
	if err != nil {
		return nil, err
	}
	for _, m := range methods {
		if m.ID != "merqa_test" {
			m.Title = policy.PaymentTitle(m.ID, m.Title, sel.Locale)
			out.PaymentMethods = append(out.PaymentMethods, m)
		}
	}
	return out, nil
}

// Receipt is OrderReceived for the visit's browser; the order's internal id stays on the server.
func (s *Service) Receipt(ctx context.Context, v Visit, id int64, key, email string) (*storeapi.OrderReceived, error) {
	resolved, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	out, err := s.OrderReceived(ctx, resolved.store, resolved.customer, resolved.sel, id, key, email)
	if err != nil {
		return nil, err
	}
	if out.Order != nil {
		out.Order.ID = ""
	}
	return out, nil
}

var (
	errOrderAccess = &storeapi.CheckoutError{Status: 403, Code: "order_access", Message: "Sign in or confirm your email to open this order."}
	errNotPayable  = &storeapi.CheckoutError{Status: 409, Code: "order_not_payable", Message: "This order can no longer be paid here."}
)

// payable loads an order its key holder may pay for.
func (s *Service) payable(ctx context.Context, v Visit, id int64, key, email string) (visit, *orders.Order, error) {
	resolved, err := s.resolve(ctx, v)
	if err != nil {
		return visit{}, nil, err
	}
	o, err := s.order(ctx, resolved.store, id, key)
	if errors.Is(err, error(errNoOrder)) {
		return visit{}, nil, &storeapi.CheckoutError{Status: 404, Code: "no_order", Message: "Order not found."}
	}
	if err != nil {
		return visit{}, nil, err
	}
	if access(o, resolved.customer, email, s.now()) != "order" {
		return visit{}, nil, errOrderAccess
	}
	return resolved, o, nil
}

func result(o *orders.Order, prefix string) *storeapi.Result {
	payment := "success"
	part, _ := o.CompanyDue()
	switch {
	case part == "deposit":
		payment = "pending"
	case o.AwaitingCompanyPayment() && !o.Confirming:
		payment = "awaiting_payment"
	case o.NeedsPayment():
		payment = "pending"
	case o.OrderState == "on-hold" || o.AwaitingCompanyPayment():
		payment = "awaiting_payment"
	}
	return &storeapi.Result{Order: storeapi.ResultOrder{ID: strconv.FormatInt(o.ID, 10), Number: o.Number, Status: o.OrderState, Key: o.OrderKey,
		ReceivedURL: receivedURL(prefix, o.OrderKey)}, Payment: storeapi.Payment{Status: payment}}
}

// PayOrder settles an unpaid order with one of the store's own payment methods.
func (s *Service) PayOrder(ctx context.Context, v Visit, id int64, key, email, method string, data []storeapi.KeyValue) (*storeapi.Result, string, error) {
	resolved, o, err := s.payable(ctx, v, id, key, email)
	if err != nil {
		return nil, "", err
	}
	if !o.NeedsPayment() || o.Disputed {
		return nil, "", errNotPayable
	}
	var checkout uuid.UUID
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		locked, err := q.LockOrder(ctx, o.ID)
		if err != nil {
			return err
		}
		if locked.Version != o.Version {
			return errNotPayable
		}
		purchase, err := q.IsPurchaseOrder(ctx, o.ID)
		if err != nil {
			return err
		}
		if purchase {
			return errNotPayable
		}
		methods, err := s.orderMethods(ctx, q, resolved.store, o)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(methods, func(m storeapi.PaymentMethod) bool { return m.ID == method && m.ID != "merqa_test" })
		if i < 0 {
			return &storeapi.CheckoutError{Status: 409, Code: "payment_method_unavailable", Message: "This payment method is not available. Choose another one."}
		}
		if err := confirmOrderPayment(ctx, q, o, method, data); err != nil {
			return err
		}
		if online[method] != "" {
			checkout, err = startOrderPayment(ctx, q, o, methods[i], data)
			return err
		}
		state := "processing"
		if method == "bacs" || method == "cheque" {
			state = "on-hold"
		}
		now := s.now()
		n, err := q.SetOrderPaymentMethod(ctx, sqlc.SetOrderPaymentMethodParams{PaymentMethod: text(method), PaymentMethodTitle: text(methods[i].Title), OrderState: text(state),
			At: pgtype.Timestamptz{Time: now, Valid: true}, ID: o.ID})
		if err != nil {
			return err
		}
		if n != 1 {
			return errNotPayable
		}
		o.OrderState, o.PaymentMethod, o.PaymentMethodTitle = state, method, methods[i].Title
		params, _ := json.Marshal(map[string]string{"method": methods[i].Title})
		return q.InsertOrderEvent(ctx, sqlc.InsertOrderEventParams{OrderID: o.ID, Kind: "payment_method", Params: params, CustomerVisible: false,
			Body: "Payment method chosen on the pay page: " + methods[i].Title + ".", EventKey: "pay:" + strconv.FormatInt(o.Version+1, 10)})
	})
	if err != nil {
		return nil, "", err
	}
	if checkout != uuid.Nil {
		answer, err := s.pay(ctx, resolved, checkout, storeapi.SubmitInput{PaymentMethod: method, PaymentData: data})
		return answer, v.Token, err
	}
	return result(o, resolved.sel.Prefix), v.Token, nil
}

// CompleteOrderPayment answers where an order's payment stands.
func (s *Service) CompleteOrderPayment(ctx context.Context, v Visit, id int64, key string) (*storeapi.Result, error) {
	resolved, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	o, err := s.order(ctx, resolved.store, id, key)
	if err != nil {
		return nil, &storeapi.CheckoutError{Status: 404, Code: "no_order", Message: "Order not found."}
	}
	return result(o, resolved.sel.Prefix), nil
}

// PayStatus is the pay page's poll: paid, awaiting_payment, pay or unavailable.
func (s *Service) PayStatus(ctx context.Context, v Visit, id int64, key, email string) (*Status, error) {
	resolved, o, err := s.payable(ctx, v, id, key, email)
	if err != nil {
		return nil, err
	}
	switch {
	case o.NeedsPayment():
		part, _ := o.CompanyDue()
		return &Status{State: "pay", PaymentPart: part}, nil
	case o.OrderState == "on-hold" || o.AwaitingCompanyPayment():
		return &Status{State: "awaiting_payment", Order: orderStatus(o, resolved.sel.Prefix)}, nil
	case o.OrderState == "processing" || o.OrderState == "completed":
		return &Status{State: "paid", Order: orderStatus(o, resolved.sel.Prefix)}, nil
	}
	return &Status{State: "unavailable"}, nil
}

// CancelOrder cancels a customer's own unpaid order and returns its stock.
func (s *Service) CancelOrder(ctx context.Context, store uuid.UUID, customer, id int64) error {
	if customer <= 0 {
		return orders.ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		return orders.Cancel(ctx, tx, store, id, customer, s.now())
	})
}

// The same shapes Jobs accepts before a purchase leaves the store (jobs metaconversions).
var (
	browserID = regexp.MustCompile(`^fb\.1\.[0-9]{13}\.[0-9]{1,20}$`)
	clickID   = regexp.MustCompile(`^fb\.1\.[0-9]{13}\.[A-Za-z0-9_-]{1,500}$`)
)

const maxUserAgent = 512

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// plain is s in lower case with only its letters and digits.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// matchingFields are the buyer's contact fields as Meta matches them: normalized, then SHA-256.
// A value that cannot be normalized with certainty gives no field rather than a wrong digest.
func matchingFields(billing map[string]any, customer int64) map[string]string {
	out := map[string]string{}
	put := func(key, value string) {
		if value != "" {
			out[key] = digest(value)
		}
	}
	if email := strings.ToLower(address(billing, "email")); email != "" {
		if parsed, err := mail.ParseAddress(email); err == nil && parsed.Address == email {
			put("em", email)
		}
	}
	// Only a number written with its country code: a national number would hash to someone else's.
	if phone := address(billing, "phone"); strings.HasPrefix(phone, "+") || strings.HasPrefix(phone, "00") {
		digits := strings.TrimLeft(strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, phone), "0")
		if len(digits) >= 7 && len(digits) <= 15 {
			put("ph", digits)
		}
	}
	put("fn", plain(address(billing, "first_name")))
	put("ln", plain(address(billing, "last_name")))
	put("ct", plain(address(billing, "city")))
	country := strings.ToLower(address(billing, "country"))
	if len(country) != 2 || strings.Trim(country, "abcdefghijklmnopqrstuvwxyz") != "" {
		country = ""
	}
	put("country", country)
	if state := strings.ToLower(address(billing, "state")); len(state) == 2 && strings.Trim(state, "abcdefghijklmnopqrstuvwxyz") == "" {
		put("st", state)
	}
	postcode := address(billing, "postcode")
	if country == "us" {
		postcode, _, _ = strings.Cut(postcode, "-")
	}
	put("zp", plain(postcode))
	if customer > 0 {
		put("external_id", strconv.FormatInt(customer, 10))
	}
	return out
}

func uniqueCookie(r *http.Request, name string, shape *regexp.Regexp) string {
	if c := r.CookiesNamed(name); len(c) == 1 && shape.MatchString(c[0].Value) {
		return c[0].Value
	}
	return ""
}

// recordConversion keeps what a consenting purchase may tell the merchant's dataset and, once the order
// is paid, announces it (jobs README "Native Meta Purchase delivery"). The context is private to the
// order's receipt, keyed by the event's UUID; the event carries the order reference only.
//
// It records nothing unless the shopper's marketing consent holds at placement, the browser sent a user
// agent, the merchant enabled conversions and at least one matching field is valid.
//
// An unpaid order's receipt is "pending" and has no event yet: whoever records the order's first paid
// transition completes that receipt and publishes the event under its intent_key, in one transaction.
func (s *Service) recordConversion(ctx context.Context, tx pgx.Tx, v visit, order int64, paid bool, billing map[string]any) error {
	agent := v.Shopper.UserAgent
	if v.Tracking == nil || agent == "" || len(agent) > maxUserAgent {
		return nil
	}
	now := s.now()
	if !policy.ReadConsent(v.Tracking, v.store.String(), v.sel.ConsentRequired(), v.Secure, now).Marketing {
		return nil
	}
	q := sqlc.New(tx)
	enabled, err := q.MetaConversionsEnabled(ctx)
	if err != nil || !enabled {
		return err
	}
	user := matchingFields(billing, v.customer.ID)
	// A loopback or private address is the proxy's, not the shopper's: it matches nobody.
	if ip := net.ParseIP(v.Shopper.IP); ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() {
		user["client_ip_address"] = ip.String()
	}
	if id := uniqueCookie(v.Tracking, "_fbp", browserID); id != "" {
		user["fbp"] = id
	}
	if id := uniqueCookie(v.Tracking, "_fbc", clickID); id != "" {
		user["fbc"] = id
	}
	if len(user) == 0 {
		return nil
	}
	user["client_user_agent"] = agent
	scheme := "http"
	if v.Secure {
		scheme = "https"
	}
	response, err := json.Marshal(map[string]any{"marketing_consent": true, "user_data": user,
		"event_source_url": (&url.URL{Scheme: scheme, Host: v.Host, Path: v.sel.Prefix + "/checkout"}).String()})
	if err != nil {
		return err
	}
	event, status := uuid.New(), "pending"
	if paid {
		status = "completed"
	}
	if err := q.InsertOrderConversion(ctx, sqlc.InsertOrderConversionParams{OrderID: order, IntentKey: event, Status: status, Response: response}); err != nil || !paid {
		return err
	}
	envelope, err := json.Marshal(map[string]any{"id": event, "store_id": v.store, "version": 1, "type": "order.conversion", "time": now.UTC(), "origin": "platform",
		"resource": map[string]string{"kind": "order", "id": strconv.FormatInt(order, 10)}})
	if err != nil {
		return err
	}
	return eventbus.PublishTx(ctx, tx, eventbus.Topic, event.String(), envelope, s.deps.Logger)
}
