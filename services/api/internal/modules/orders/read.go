package orders

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math"
	"math/big"
	"slices"
	"strings"
	"tabcommerce.io/domain/commerce/business"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// record is one order as its writes need it: the order, its lines and its shipments.
type record struct {
	sqlc.AdminOrdersByIDRow
	store        uuid.UUID
	lines        []sqlc.AdminOrderLinesRow
	shipping     []sqlc.AdminOrderShippingLinesRow
	fulfillments []sqlc.AdminOrderFulfillmentsRow
	refunds      []sqlc.AdminOrderRefundsRow
	returns      []sqlc.AdminOrderReturnLinesRow
}

func load(ctx context.Context, q *sqlc.Queries, store uuid.UUID, id int64) (*record, error) {
	if id < 1 {
		return nil, ErrNotFound
	}
	found, err := loadMany(ctx, q, store, []int64{id})
	if err != nil {
		return nil, err
	}
	if found[id] == nil {
		return nil, ErrNotFound
	}
	return found[id], nil
}

// loadMany reads the named orders in six statements, whatever their number.
func loadMany(ctx context.Context, q *sqlc.Queries, store uuid.UUID, ids []int64) (map[int64]*record, error) {
	rows, err := q.AdminOrdersByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*record, len(rows))
	for _, r := range rows {
		out[r.ID] = &record{AdminOrdersByIDRow: r, store: store}
	}
	if len(out) == 0 {
		return out, nil
	}
	lines, err := q.AdminOrderLines(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, l := range lines {
		out[l.OrderID].lines = append(out[l.OrderID].lines, l)
	}
	shipping, err := q.AdminOrderShippingLines(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, l := range shipping {
		out[l.OrderID].shipping = append(out[l.OrderID].shipping, l)
	}
	fulfillments, err := q.AdminOrderFulfillments(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, f := range fulfillments {
		out[f.OrderID].fulfillments = append(out[f.OrderID].fulfillments, f)
	}
	refunds, err := q.AdminOrderRefunds(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range refunds {
		out[r.OrderID].refunds = append(out[r.OrderID].refunds, r)
	}
	returns, err := q.AdminOrderReturnLines(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range returns {
		out[r.OrderID].returns = append(out[r.OrderID].returns, r)
	}
	return out, nil
}

func (o *record) decimals() int { return int(o.PriceDecimals) }

// holdsFunds: money the store took for this order and has not fully given back.
func (o *record) holdsFunds() bool {
	return o.FundsState == "paid" || o.FundsState == "captured" || o.FundsState == "partially_refunded"
}

// offline: the store took the money itself (cash, bank transfer), so no payment provider is involved.
func (o *record) offline() bool { return o.ProviderReference == "" }

func (o *record) draft() bool {
	return o.OrderState == "checkout-draft" && (o.Source == "admin" || business.Snapshot(o.BusinessPurchase) != nil)
}

func (o *record) token() string { return versionToken(o.ID, o.Version) }

func (o *record) line(id int64) *sqlc.AdminOrderLinesRow {
	for i := range o.lines {
		if o.lines[i].ID == id {
			return &o.lines[i]
		}
	}
	return nil
}

// shipmentID is the number the API names a shipment by: the store keys shipments by UUID, and the
// contract's shipment id is an integer a browser can hold, so it is 53 bits of the UUID's digest.
func shipmentID(id uuid.UUID) int64 {
	sum := sha256.Sum256(id[:])
	return int64(binary.BigEndian.Uint64(sum[:8])>>11) | 1
}

func (o *record) fulfillment(id int64) *sqlc.AdminOrderFulfillmentsRow {
	for i := range o.fulfillments {
		if shipmentID(o.fulfillments[i].ID) == id {
			return &o.fulfillments[i]
		}
	}
	return nil
}

type shippedItem struct {
	LineID   int64 `json:"line_id"`
	Quantity int   `json:"quantity"`
}

func shippedItems(raw []byte) []shippedItem {
	var items []shippedItem
	_ = json.Unmarshal(raw, &items)
	return items
}

func shipment(f sqlc.AdminOrderFulfillmentsRow) Shipment {
	out := Shipment{ID: shipmentID(f.ID), Status: f.Status, Items: []ShipmentItem{}, Carrier: f.TrackingCompany, TrackingNumber: f.TrackingNumber,
		TrackingURL: safeTrackingURL(f.TrackingUrl), ShippedAt: gmt(f.CreatedAt)}
	for _, it := range shippedItems(f.Items) {
		out.Items = append(out.Items, ShipmentItem{LineItemID: it.LineID, Quantity: it.Quantity})
	}
	if f.LocationID.Valid {
		id := f.LocationID.Int64
		out.LocationID = &id
	}
	return out
}

// shipped counts shipped units per line, leaving out one shipment (the one being replaced).
func (o *record) shipped(except uuid.UUID) map[int64]int {
	out := map[int64]int{}
	for _, f := range o.fulfillments {
		if f.ID == except {
			continue
		}
		for _, it := range shippedItems(f.Items) {
			out[it.LineID] += it.Quantity
		}
	}
	return out
}

// refundedUnits reads a refund's units per line. The store's own refunds list them; a refund the
// payment ledger confirmed keeps the ledger's map of line to allocation.
func refundedUnits(raw []byte) map[int64]int {
	out := map[int64]int{}
	var list []shippedItem
	if json.Unmarshal(raw, &list) == nil {
		for _, l := range list {
			out[l.LineID] += l.Quantity
		}
		return out
	}
	var byLine map[int64]struct {
		Quantity int `json:"quantity"`
	}
	if json.Unmarshal(raw, &byLine) == nil {
		for id, l := range byLine {
			out[id] += l.Quantity
		}
	}
	return out
}

// facts are what an order's refunds and returns say about its lines.
type facts struct {
	refunded map[int64]int // units refunded, the store's own and the ledger's
	returned map[int64]int // units a return received
}

func (o *record) facts() facts {
	out := facts{refunded: map[int64]int{}, returned: map[int64]int{}}
	for _, l := range o.lines {
		out.refunded[l.ID] = int(l.RefundedQty)
	}
	for _, r := range o.refunds {
		if r.Ledgered {
			for id, n := range refundedUnits(r.Lines) {
				out.refunded[id] += n
			}
		}
	}
	for _, r := range o.returns {
		if r.LineID > 0 {
			out.returned[r.LineID] += int(r.ReceivedQty)
		}
	}
	return out
}

// pending is what each line may still ship: a received unit was already shipped and may also have been refunded.
// A line with nothing to ship (a virtual product) has none.
func (o *record) pending(f facts, except uuid.UUID) map[int64]int {
	shipped := o.shipped(uuid.Nil)
	out := map[int64]int{}
	for _, l := range o.lines {
		if !l.Virtual {
			out[l.ID] = max(0, int(l.Quantity)-max(shipped[l.ID], f.returned[l.ID])-max(0, f.refunded[l.ID]-f.returned[l.ID]))
		}
	}
	// A tracking edit may retain the original quantity, including returned units.
	if except != uuid.Nil {
		for _, shipment := range o.fulfillments {
			if shipment.ID == except {
				for _, item := range shippedItems(shipment.Items) {
					out[item.LineID] += item.Quantity
				}
			}
		}
	}
	return out
}

func lineName(l sqlc.AdminOrderLinesRow) string {
	return orderLineTitle(l.Title, l.VariantTitle)
}

func orderLineTitle(title, variant string) string {
	if variant != "" {
		return title + " - " + variant
	}
	return title
}

func author(kind, name string) string {
	if name != "" {
		return name
	}
	switch kind {
	case "staff":
		return "Staff"
	case "customer":
		return "Customer"
	}
	return "System"
}

func stamped(t pgtype.Timestamptz) string {
	if !t.Valid {
		return ""
	}
	return gmt(t.Time)
}

// symbols are the currency signs the Admin prints beside amounts; any other currency shows its code.
var symbols = map[string]string{"USD": "$", "EUR": "€", "GBP": "£", "JPY": "¥", "CNY": "¥", "CHF": "CHF", "CAD": "$", "AUD": "$", "NZD": "$",
	"SEK": "kr", "NOK": "kr", "DKK": "kr", "PLN": "zł", "CZK": "Kč", "HUF": "Ft", "INR": "₹", "KRW": "₩", "BRL": "R$", "MXN": "$", "SGD": "$", "HKD": "$"}

func symbol(currency string) string {
	if s := symbols[currency]; s != "" {
		return s
	}
	return currency
}

func summary(r sqlc.AdminOrdersRow) OrderSummary {
	billing := address(r.BillingAddress)
	return OrderSummary{ID: r.ID, Number: r.Number, Status: r.OrderState, Currency: r.Currency, Total: amount(r.TotalAmount, int(r.PriceDecimals)),
		CustomerName: strings.TrimSpace(billing.FirstName + " " + billing.LastName), CustomerEmail: billing.Email, ItemsCount: int(r.ItemCount),
		PaymentMethodTitle: r.PaymentMethodTitle, DateCreated: gmt(r.CreatedAt), DateModified: gmt(r.UpdatedAt)}
}

// attention are the order's open payment situations: a dispute the payment provider opened holds the
// order's fulfilment until the provider decides it.
func attention(holds []string, id int64, reference, currency string, since time.Time) []PaymentAttention {
	for _, hold := range holds {
		if hold == "dispute" {
			sum := sha256.Sum256([]byte("dispute\x00" + ref(id)))
			return []PaymentAttention{{ID: hex.EncodeToString(sum[:6]), Code: "dispute_open", RaisedAt: since.UTC().Format(time.RFC3339), Payment: reference, Currency: currency}}
		}
	}
	return nil
}

// fulfillmentStatus is what the order's shipments cover of what it still has to ship.
func fulfillmentStatus(o *record, f facts) string {
	if len(o.fulfillments) == 0 {
		return "no_fulfillments"
	}
	left := 0
	for _, n := range o.pending(f, uuid.Nil) {
		left += n
	}
	shipped := 0
	for _, n := range o.shipped(uuid.Nil) {
		shipped += n
	}
	switch {
	case shipped == 0:
		return "unfulfilled"
	case left == 0:
		return "fulfilled"
	}
	return "partially_fulfilled"
}

// locations groups the order's plan by location, in plan order, with what is still to ship from each.
func locations(plan []sqlc.AdminOrderPlanRow, fulfillments []sqlc.AdminOrderFulfillmentsRow, pending map[int64]int) []FulfillmentLocation {
	remaining := maps.Clone(pending)
	out := []FulfillmentLocation{}
	type at struct{ location, line int64 }
	located, anywhere := map[at]int{}, map[int64]int{}
	for _, f := range fulfillments {
		for _, it := range shippedItems(f.Items) {
			if f.LocationID.Valid {
				located[at{f.LocationID.Int64, it.LineID}] += it.Quantity
			} else {
				anywhere[it.LineID] += it.Quantity
			}
		}
	}
	index := map[int64]int{}
	for _, p := range plan {
		i, seen := index[p.LocationID]
		if !seen {
			i = len(out)
			index[p.LocationID] = i
			out = append(out, FulfillmentLocation{
				LocationID: p.LocationID, Name: p.LocationName, CountryCode: p.CountryCode,
				State: p.State, City: p.City, Postcode: p.Postcode, Address: p.Address, Phone: p.Phone,
				Lines: []FulfillmentLocationLine{},
			})
		}
		// Units shipped from here first, then units shipped without a recorded location, in plan order.
		quantity := int(p.Quantity)
		here := min(quantity, located[at{p.LocationID, p.LineID}])
		located[at{p.LocationID, p.LineID}] -= here
		loose := min(quantity-here, anywhere[p.LineID])
		anywhere[p.LineID] -= loose
		// Refunds and returns reduce the open units across all locations of this line.
		open := min(quantity-here-loose, remaining[p.LineID])
		remaining[p.LineID] -= open
		out[i].Lines = append(out[i].Lines, FulfillmentLocationLine{ItemID: p.LineID, Quantity: quantity, Unfulfilled: open, Backorder: p.Backorder})
	}
	return out
}

// detail is the whole order as the API answers it.
func (o *record) detail(ctx context.Context, q *sqlc.Queries, store uuid.UUID) (Order, error) {
	f := o.facts()
	discounts, err := q.AdminOrderDiscounts(ctx, o.ID)
	if err != nil {
		return Order{}, err
	}
	notes, err := q.AdminOrderNotes(ctx, o.ID)
	if err != nil {
		return Order{}, err
	}
	plan, err := q.AdminOrderPlan(ctx, o.ID)
	if err != nil {
		return Order{}, err
	}
	// Earlier orders can have virtual lines in the plan. Keep stock records
	// for restocking, but only expose lines eligible for physical shipment.
	pending := o.pending(f, uuid.Nil)
	plan = slices.DeleteFunc(plan, func(p sqlc.AdminOrderPlanRow) bool {
		_, shippable := pending[p.LineID]
		return !shippable
	})
	issues := attention(o.FulfillmentHolds, o.ID, o.ProviderReference, o.Currency, o.UpdatedAt)
	if len(issues) > 0 {
		matches, err := q.AdminOrderDisputePayments(ctx, o.ID)
		if err != nil {
			return Order{}, err
		}
		if len(matches) == 1 && matches[0].PaymentReference == o.ProviderReference {
			payment := matches[0]
			issues[0].Provider = payment.Provider
			issues[0].PaymentURL = disputePaymentURL(payment.Provider, payment.Mode, payment.PaymentReference)
			if payment.Lost {
				issues[0].Code = "dispute_lost"
			}
		}
	}
	d := o.decimals()
	out := Order{
		PaymentAttention: issues, PickupPoint: pickupPoint(o.PickupPoint),
		MarketID: o.MarketID, LocationNeeded: o.LocationNeeded, FulfillmentLocations: locations(plan, o.fulfillments, pending), LocationVersion: o.token(),
		Business: business.Snapshot(o.BusinessPurchase), ManualDraft: o.draft(), ID: o.ID, Number: o.Number, Status: o.OrderState, Currency: o.Currency, CurrencySymbol: symbol(o.Currency),
		PricesIncludeTax: o.PricesIncludeTax, CustomerID: o.CustomerID, CustomerNote: o.CustomerNote, Billing: address(o.BillingAddress),
		Shipping: address(o.ShippingAddress), PaymentMethod: o.PaymentMethod, PaymentMethodTitle: o.PaymentMethodTitle, TransactionID: o.ProviderReference,
		CreatedVia: o.Source, LineItems: []LineItem{}, ShippingLines: []ShippingLine{}, FeeLines: []FeeLine{}, CouponLines: []CouponLine{},
		DiscountTotal: amount(o.DiscountTotal, d), ShippingTotal: amount(o.ShippingTotal, d), TotalTax: amount(o.TaxTotal, d), Total: amount(o.TotalAmount, d),
		TotalRefunded: amount(o.RefundedTotal, d), Refunds: []OrderRefund{}, Shipments: []Shipment{}, ShipmentsAvailable: shippable(o) == nil,
		FulfillmentStatus: fulfillmentStatus(o, f), Notes: []OrderNote{}, DateCreated: gmt(o.CreatedAt), DatePaid: stamped(o.PaidAt),
		DateCompleted: stamped(o.CompletedAt), DateModified: gmt(o.UpdatedAt),
	}
	for _, p := range plan {
		out.FulfillmentPlan = append(out.FulfillmentPlan, FulfillmentLine{ItemID: p.LineID, OwnerID: p.OwnerID, LocationID: p.LocationID, Quantity: int(p.Quantity), Backorder: p.Backorder})
	}
	subtotal := new(big.Rat)
	for _, l := range o.lines {
		subtotal.Add(subtotal, rat(l.SubtotalNet))
		meta := []LineItemMeta{}
		_ = json.Unmarshal(l.Customization, &meta)
		out.LineItems = append(out.LineItems, LineItem{ID: l.ID, Name: lineName(l), ProductID: l.ProductID, VariationID: l.VariantID, SKU: l.Sku, Quantity: int(l.Quantity),
			RefundedQuantity: f.refunded[l.ID], PendingQuantity: pending[l.ID], Subtotal: amount(l.SubtotalNet, d), Total: amount(l.TotalNet, d),
			TotalTax: amount(l.TotalTax, d), ImageURL: l.ImageUrl, Meta: meta})
	}
	out.Subtotal = amount(decimal(subtotal), d)
	for _, s := range o.shipping {
		out.ShippingLines = append(out.ShippingLines, ShippingLine{ID: s.ID, MethodTitle: s.MethodTitle, Total: amount(s.Amount, d), TotalTax: amount(s.Tax, d),
			RefundedTotal: amount(s.RefundedTotal, d), RefundedTax: amount(s.RefundedTax, d)})
	}
	for _, c := range discounts {
		code := c.Code
		if code == "" {
			code = c.Title
		}
		out.CouponLines = append(out.CouponLines, CouponLine{Code: code, Discount: amount(c.DiscountAmount, d)})
	}
	for _, r := range o.refunds {
		out.Refunds = append(out.Refunds, OrderRefund{ID: r.ID, Amount: amount(r.Amount, d), Reason: r.Reason, RefundedPayment: r.Ledgered && r.Kind != "external", DateCreated: gmt(r.CreatedAt)})
	}
	for _, s := range o.fulfillments {
		out.Shipments = append(out.Shipments, shipment(s))
	}
	for _, n := range notes {
		var params map[string]string
		if len(n.Params) > 0 {
			if err := json.Unmarshal(n.Params, &params); err != nil {
				return Order{}, err
			}
		}
		out.Notes = append(out.Notes, OrderNote{Kind: n.Kind, Params: params, ID: n.ID, Author: author(n.AuthorKind, n.AuthorName), Text: n.Body, CustomerNote: n.CustomerVisible,
			DateCreated: gmt(n.CreatedAt), Email: noteEmail(n.EmailMeta)})
	}
	return out, nil
}

type filter struct {
	page, perPage                                int
	archive, tag                                 string
	search, status, payment, fulfilment, service string
	customer                                     int64
	from, before                                 *time.Time
	disputed, clear                              bool
}

// countAhead is how far past a page the order list counts. A list of more
// orders reports a multiple of it as its total and says there are more.
const countAhead = 10000

// page reads one page of the order list and how many orders match: all of
// them, or with more set the multiple of countAhead past the page.
func (s *Service) page(ctx context.Context, store uuid.UUID, f filter) (rows []sqlc.AdminOrdersRow, total int, more bool, err error) {
	if f.page < 1 {
		f.page = 1
	}
	if f.perPage < 1 || f.perPage > 100 {
		f.perPage = 25
	}
	at := func(t *time.Time) pgtype.Timestamptz {
		if t == nil {
			return pgtype.Timestamptz{}
		}
		return stamp(*t)
	}
	search := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(f.search), "#"))
	// The pattern is matched literally: the shopper's name may hold LIKE's own characters.
	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(search)) + "%"
	start := (f.page - 1) * f.perPage
	if start > math.MaxInt32-f.perPage-2*countAhead {
		return nil, 0, false, nil // no store holds a page this far out
	}
	limit := ((start+f.perPage)/countAhead + 1) * countAhead
	rows, err = sqlc.New(unprepared{s.deps.DB}).AdminOrders(ctx, sqlc.AdminOrdersParams{ServiceFilter: f.service, Payment: f.payment, Fulfillment: f.fulfilment, StartAt: int32(start),
		PageSize: int32(f.perPage), CountLimit: int32(limit + 1), Status: f.status, CustomerID: f.customer, CreatedFrom: at(f.from), CreatedBefore: at(f.before),
		ArchiveFilter: f.archive, Tag: f.tag, Disputed: f.disputed, ClearHolds: f.clear, Search: search, SearchPattern: pattern})
	if err != nil {
		return nil, 0, false, err
	}
	if len(rows) > 0 {
		total = int(rows[0].Total)
	}
	if total > limit {
		return rows, limit, true, nil
	}
	return rows, total, false, nil
}

// unprepared runs a statement without a server-side prepared statement, so
// PostgreSQL plans it for the arguments it is given. A prepared statement
// settles on one plan for every set of filters after a few runs, and for the
// order list that plan reads every order.
type unprepared struct{ sqlc.DBTX }

func (d unprepared) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return d.DBTX.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
}
