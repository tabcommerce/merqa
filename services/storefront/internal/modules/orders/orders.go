// Package orders reads the store's own orders for the pages that show them
// (order received, order pay, the customer account) and cancels an unpaid one,
// returning its stock.
package orders

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/domain/commerce/business"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/discovery"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

var (
	ErrNotFound = errors.New("orders: no such order")
	// ErrNotCancellable: the order is paid, fulfilled or already closed.
	ErrNotCancellable = errors.New("orders: the order can no longer be cancelled")
)

// Order is an order with its lines and charges.
type Order struct {
	sqlc.NativeOrderRow
	Lines     []sqlc.NativeOrderLinesRow
	Shipping  []sqlc.NativeOrderShippingLinesRow
	Discounts []sqlc.NativeOrderDiscountsRow
}

// Read loads an order by id, or by its key alone when id is zero. A key given
// with an id must be the order's.
func Read(ctx context.Context, q *sqlc.Queries, store uuid.UUID, id int64, key string) (*Order, error) {
	row, err := q.NativeOrder(ctx, sqlc.NativeOrderParams{ID: id, OrderKey: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if key != "" && row.OrderKey != key {
		return nil, ErrNotFound
	}
	out := &Order{NativeOrderRow: row}
	if out.Lines, err = q.NativeOrderLines(ctx, []int64{row.ID}); err != nil {
		return nil, err
	}
	if out.Shipping, err = q.NativeOrderShippingLines(ctx, row.ID); err != nil {
		return nil, err
	}
	if out.Discounts, err = q.NativeOrderDiscounts(ctx, row.ID); err != nil {
		return nil, err
	}
	return out, nil
}

// Translate writes the order's lines in the page's language (discovery.NameOrderLines); the stored order keeps its words.
func (o *Order) Translate(ctx context.Context, db discovery.DBTX, sel markets.Selection) error {
	return TranslateLines(ctx, db, sel, o.Lines)
}

// TranslateLines writes order lines in the page's language, as Order.Translate.
func TranslateLines(ctx context.Context, db discovery.DBTX, sel markets.Selection, rows []sqlc.NativeOrderLinesRow) error {
	lines := make([]discovery.OrderLine, len(rows))
	for i := range rows {
		l := &rows[i]
		lines[i] = discovery.OrderLine{ProductID: l.ProductID, VariantID: l.VariantID, Title: &l.Title, VariantTitle: &l.VariantTitle}
	}
	return discovery.New(db).NameOrderLines(ctx, sel.Market.ID, sel.Locale, lines)
}

// Minor reads a stored amount (major units, six places) as minor units, rounded half up.
func Minor(amount string, decimals int) int64 {
	r, ok := new(big.Rat).SetString(amount)
	if !ok {
		return 0
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)
	r.Mul(r, new(big.Rat).SetInt(scale))
	r.Add(r, big.NewRat(1, 2))
	n := new(big.Int).Quo(r.Num(), r.Denom())
	if r.Sign() < 0 && new(big.Int).Rem(r.Num(), r.Denom()).Sign() != 0 {
		n.Sub(n, big.NewInt(1))
	}
	return n.Int64()
}

func (o *Order) minor(amounts ...string) int64 {
	sum := new(big.Rat)
	for _, a := range amounts {
		if r, ok := new(big.Rat).SetString(a); ok {
			sum.Add(sum, r)
		}
	}
	return Minor(sum.FloatString(6), int(o.PriceDecimals))
}

// CompanyDue returns the current instalment from the frozen agreement.
func (o *Order) CompanyDue() (string, int64) {
	if o.CompanyCardEligible {
		if p := business.Snapshot(o.BusinessPurchase); p != nil {
			if p.DepositReceived {
				return "balance", Minor(p.BalanceAmount, int(o.PriceDecimals))
			}
			return "deposit", Minor(p.DepositAmount, int(o.PriceDecimals))
		}
	}
	return "", Minor(o.TotalAmount, int(o.PriceDecimals))
}

// AwaitingCompanyPayment includes offline agreements and held deposits.
func (o *Order) AwaitingCompanyPayment() bool {
	if o.FundsState != "unpaid" || o.OrderState == "cancelled" {
		return false
	}
	p := business.Snapshot(o.BusinessPurchase)
	return p != nil && p.DepositPercent > 0
}

// NeedsPayment: the shopper can still pay for the order on its pay page.
func (o *Order) NeedsPayment() bool {
	return o.FundsState == "unpaid" && (o.CompanyCardEligible || (o.OrderState == "pending" || o.OrderState == "failed") && !o.AwaitingCompanyPayment())
}

// Email is the address the order was placed with.
func (o *Order) Email() string {
	var a struct {
		Email string `json:"email"`
	}
	_ = json.Unmarshal(o.BillingAddress, &a)
	return strings.TrimSpace(a.Email)
}

// ShownStatus is the status key a shopper page shows for an order. The order's own state says how far
// its fulfilment is and a refund never moves it, so a wholly refunded order reads refunded instead,
// unless it was cancelled or failed, which already says how it ended. The key is one of pending,
// processing, on-hold, completed, cancelled, failed, refunded; the theme translates it.
func ShownStatus(orderState, fundsState string) string {
	if fundsState == "refunded" && orderState != "cancelled" && orderState != "failed" {
		return "refunded"
	}
	return orderState
}

func BuyerPaymentState(state, funds string, disputed, confirming bool) string {
	if disputed {
		return "disputed"
	}
	if confirming && state != "cancelled" && state != "failed" {
		return "processing"
	}
	return PaymentState(state, funds)
}

// PaymentState is where the order's money stands, as a key: refunded, partially_refunded, paid, failed or none.
func PaymentState(orderState, fundsState string) string {
	switch {
	case fundsState == "refunded" || fundsState == "partially_refunded":
		return fundsState
	case fundsState == "paid" || fundsState == "captured":
		return "paid"
	case orderState == "failed":
		return "failed"
	}
	return "none"
}

// StatusName is the English name of a status key, for a page that has no translation of the key.
func StatusName(state string) string {
	switch state {
	case "pending":
		return "Pending payment"
	case "processing":
		return "Processing"
	case "on-hold":
		return "On hold"
	case "completed":
		return "Completed"
	case "cancelled":
		return "Cancelled"
	case "failed":
		return "Failed"
	case "refunded":
		return "Refunded"
	}
	return state
}

func orderAddress(raw []byte, locale string) storeapi.OrderAddress {
	var a map[string]any
	_ = json.Unmarshal(raw, &a)
	get := func(key string) string {
		s, _ := a[key].(string)
		return strings.TrimSpace(s)
	}
	out := storeapi.OrderAddress{FirstName: get("first_name"), LastName: get("last_name"), Company: get("company"), Address1: get("address_1"), Address2: get("address_2"),
		City: get("city"), State: get("state"), StateCode: get("state"), Postcode: get("postcode"), CountryCode: strings.ToUpper(get("country")), Phone: get("phone")}
	if out.CountryCode != "" {
		out.Country = markets.CountryName(out.CountryCode, locale)
	}
	return out
}

// Format writes minor units as the theme's money filter prints them in the order's market language,
// e.g. "1.234,50 €" in German and "€1,234.50" in Chinese (storefront.FormatMoney).
func Format(minor int64, currency string, decimals int, locale string) string {
	return storefront.FormatMoney(minor, decimals, currency, locale)
}

// Line is an order line as pages show it: amounts carry their tax when the order's prices include it.
func (o *Order) Line(l sqlc.NativeOrderLinesRow) storeapi.OrderLine {
	out := storeapi.OrderLine{Virtual: l.Virtual, Digital: l.Digital, ProductID: l.ProductID, VariationID: l.VariantID, Name: l.Title, SKU: l.Sku, Quantity: int(l.Quantity), Image: l.ImageUrl, Attributes: []storeapi.OrderAttribute{}}
	_ = json.Unmarshal(l.Customization, &out.Customization)
	if l.VariantTitle != "" {
		// The variant title names the variant on its own ("M / Blue"), in the merchant's words: no label in any one language.
		out.Attributes = append(out.Attributes, storeapi.OrderAttribute{Value: l.VariantTitle})
	}
	if o.PricesIncludeTax {
		out.Subtotal, out.Total = o.minor(l.SubtotalNet, l.SubtotalTax), o.minor(l.TotalNet, l.TotalTax)
	} else {
		out.Subtotal, out.Total = o.minor(l.SubtotalNet), o.minor(l.TotalNet)
	}
	return out
}

// CompanyDetails projects the same historical terms onto receipts and account orders.
func CompanyDetails(raw []byte, decimals int, settled bool) (*storeapi.CompanyPurchase, *storeapi.CompanyDeposit) {
	p := business.Snapshot(raw)
	if p == nil {
		return nil, nil
	}
	purchase := &storeapi.CompanyPurchase{
		LocationID: p.LocationID, Company: p.Company, Location: p.Location, PO: p.PO,
		Terms: p.Terms, Review: p.Review, TaxExempt: p.TaxExempt, ReverseCharge: p.ReverseCharge,
	}
	if p.DepositPercent <= 0 {
		return purchase, nil
	}
	return purchase, &storeapi.CompanyDeposit{
		Percent: p.DepositPercent, Amount: Minor(p.DepositAmount, decimals), Balance: Minor(p.BalanceAmount, decimals),
		Terms: p.Terms, Received: p.DepositReceived, Settled: settled,
	}
}

// Received is the order as the order-received, pay and account pages show it.
func (o *Order) Received(locale string) storeapi.ReceivedOrder {
	out := storeapi.ReceivedOrder{ID: strconv.FormatInt(o.ID, 10), Number: o.Number, Status: ShownStatus(o.OrderState, o.FundsState), StatusName: StatusName(ShownStatus(o.OrderState, o.FundsState)),
		CreatedAt: o.CreatedAt.UTC().Format(time.RFC3339), Currency: o.Currency, CurrencyDecimals: int(o.PriceDecimals), CurrencySymbol: storefront.CurrencySymbol(o.Currency), Email: o.Email(),
		CustomerNote: o.CustomerNote, PaymentMethod: o.PaymentMethod, PaymentMethodTitle: storefront.PaymentTitle(o.PaymentMethod, o.PaymentMethodTitle, locale), ShippingMethods: []string{}, NeedsPayment: o.NeedsPayment(),
		BankAccounts: []storeapi.BankAccount{}, LineItems: []storeapi.OrderLine{}, BillingAddress: orderAddress(o.BillingAddress, locale), ShippingAddress: orderAddress(o.ShippingAddress, locale)}
	out.CompanyPurchase, out.CompanyDeposit = CompanyDetails(o.BusinessPurchase, int(o.PriceDecimals), o.PaidAt.Valid)
	var point storeapi.ReceivedPickupPoint
	if json.Unmarshal(o.PickupPoint, &point) == nil && point.Name != "" {
		out.PickupPoint = &point
	}
	var subtotalTax []string
	for _, l := range o.Lines {
		out.LineItems = append(out.LineItems, o.Line(l))
		subtotalTax = append(subtotalTax, l.SubtotalTax)
	}
	for _, s := range o.Shipping {
		out.ShippingMethods = append(out.ShippingMethods, s.MethodTitle)
	}
	out.Totals = storeapi.OrderTotals{Subtotal: o.minor(o.SubtotalAmount), Discount: o.minor(o.DiscountTotal), Shipping: o.minor(o.ShippingTotal), Tax: o.minor(o.TaxTotal),
		Total: o.minor(o.TotalAmount), Refunded: o.minor(o.RefundedTotal)}
	if o.PricesIncludeTax {
		out.TaxIncluded = true
		out.Totals.Subtotal = o.minor(append(subtotalTax, o.SubtotalAmount)...)
		out.Totals.Discount = o.minor(o.DiscountTotal, o.DiscountTax)
		out.Totals.Shipping = o.minor(o.ShippingTotal, o.ShippingTax)
	}
	out.PaymentState = BuyerPaymentState(o.OrderState, o.FundsState, o.Disputed, o.Confirming)
	return out
}

type unit struct {
	Owner    int64 `json:"owner_id"`
	Location int64 `json:"location_id"`
	Quantity int64 `json:"quantity"`
}

// Movement is one balance change for the stock ledger.
type Movement struct {
	Owner      int64 `json:"owner_id"`
	Location   int64 `json:"location_id"`
	Before     int64 `json:"before_balance"`
	After      int64 `json:"after_balance"`
	OwnerTotal int64 `json:"owner_total"`
	Delta      int64 `json:"delta"`
}

// Record writes balance changes to the stock ledger with each owner's new total.
func Record(ctx context.Context, tx pgx.Tx, store uuid.UUID, reason string, order int64, moves []Movement) error {
	q := sqlc.New(tx)
	if len(moves) == 0 {
		return nil
	}
	var owners []int64
	for _, m := range moves {
		owners = append(owners, m.Owner)
	}
	if err := platformevents.Publish(ctx, tx, "inventory.changed", 0, owners...); err != nil {
		return err
	}
	totals, err := q.OwnerStockTotals(ctx, owners)
	if err != nil {
		return err
	}
	byOwner := map[int64]int64{}
	for _, t := range totals {
		byOwner[t.OwnerID] = t.Total
	}
	for i := range moves {
		moves[i].OwnerTotal = byOwner[moves[i].Owner]
	}
	raw, err := json.Marshal(moves)
	if err != nil {
		return err
	}
	return q.InsertStockMovements(ctx, sqlc.InsertStockMovementsParams{Reason: reason, ReferenceKind: "order", ReferenceID: strconv.FormatInt(order, 10), Movements: raw})
}

// Cancel closes an order that is still unpaid and gives back the stock it
// took, in the caller's transaction. customer, when set, must own the order.
func Cancel(ctx context.Context, tx pgx.Tx, store uuid.UUID, id, customer int64, now time.Time) error {
	q := sqlc.New(tx)
	row, err := q.LockOrder(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && customer > 0 && row.CustomerID != customer {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	state := row.StockState
	if state == "reduced" {
		state = "released"
	}
	at := pgtype.Timestamptz{Time: now, Valid: true}
	n, err := q.CancelOrder(ctx, sqlc.CancelOrderParams{StockState: state, At: at, ID: id})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrNotCancellable
	}
	if row.StockState == "reduced" {
		plan, err := q.OrderFulfillmentPlan(ctx, id)
		if err != nil {
			return err
		}
		// One entry per balance: the plan can name a balance on several lines.
		var returned []unit
		for _, p := range plan {
			if p.OwnerID <= 0 || p.LocationID <= 0 || p.Backorder || p.Quantity <= 0 {
				continue
			}
			i := slices.IndexFunc(returned, func(u unit) bool { return u.Owner == p.OwnerID && u.Location == p.LocationID })
			if i < 0 {
				returned = append(returned, unit{Owner: p.OwnerID, Location: p.LocationID})
				i = len(returned) - 1
			}
			returned[i].Quantity += int64(p.Quantity)
		}
		if len(returned) > 0 {
			raw, err := json.Marshal(returned)
			if err != nil {
				return err
			}
			rows, err := q.RestoreStock(ctx, raw)
			if err != nil {
				return err
			}
			moves := make([]Movement, 0, len(rows))
			for _, r := range rows {
				moves = append(moves, Movement{Owner: r.OwnerID, Location: r.LocationID, Before: r.BeforeBalance, After: r.AfterBalance, Delta: r.AfterBalance - r.BeforeBalance})
			}
			if err := Record(ctx, tx, store, "order_cancelled", id, moves); err != nil {
				return err
			}
		}
		if err := q.ReleaseOrderLines(ctx, id); err != nil {
			return err
		}
	}
	if err := platformevents.Publish(ctx, tx, "order.cancelled", 0, id); err != nil {
		return err
	}
	return q.InsertOrderEvent(ctx, sqlc.InsertOrderEventParams{OrderID: id, CustomerVisible: true, Body: "Order cancelled.", Kind: "cancelled", EventKey: "cancelled"})
}
