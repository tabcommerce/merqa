package orders

import (
	"encoding/json"
	"math"
	"math/big"
	"strconv"
	"strings"
	"tabcommerce.io/domain/commerce/business"
	"time"
)

type OrderAddress struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Company   string `json:"company"`
	Address1  string `json:"address_1"`
	Address2  string `json:"address_2"`
	City      string `json:"city"`
	State     string `json:"state"`
	Postcode  string `json:"postcode"`
	Country   string `json:"country"`
	Email     string `json:"email,omitempty"`
	Phone     string `json:"phone"`
}

// OrderSummary is one row of the order list.
type OrderSummary struct {
	ID                 int64  `json:"id"`
	Number             string `json:"number"`
	Status             string `json:"status"`
	Currency           string `json:"currency"`
	Total              string `json:"total"`
	CustomerName       string `json:"customer_name"`
	CustomerEmail      string `json:"customer_email"`
	ItemsCount         int    `json:"items_count"`
	PaymentMethodTitle string `json:"payment_method_title"`
	DateCreated        string `json:"date_created" doc:"GMT"`
	DateModified       string `json:"date_modified"`
}

type LineItem struct {
	ID               int64          `json:"id"`
	Name             string         `json:"name"`
	ProductID        int64          `json:"product_id"`
	VariationID      int64          `json:"variation_id"`
	SKU              string         `json:"sku"`
	Quantity         int            `json:"quantity"`
	RefundedQuantity int            `json:"refunded_quantity"`
	PendingQuantity  int            `json:"pending_quantity" doc:"Remaining original-order shipment allowance: quantity − refunded − received returns − shipped"`
	Subtotal         string         `json:"subtotal" doc:"Before discounts, excluding tax"`
	Total            string         `json:"total" doc:"After discounts, excluding tax"`
	TotalTax         string         `json:"total_tax"`
	ImageURL         string         `json:"image_url,omitempty"`
	Meta             []LineItemMeta `json:"meta" doc:"Shown options, e.g. Size: M"`
}

type LineItemMeta struct {
	File  bool   `json:"file,omitempty"`
	Label string `json:"label"`
	Value string `json:"value"`
}

type ShippingLine struct {
	RefundedTotal string `json:"refunded_total"`
	RefundedTax   string `json:"refunded_tax"`
	ID            int64  `json:"id"`
	MethodTitle   string `json:"method_title"`
	Total         string `json:"total"`
	TotalTax      string `json:"total_tax"`
}

type FeeLine struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Total string `json:"total"`
}

type CouponLine struct {
	Code     string `json:"code"`
	Discount string `json:"discount"`
}

type OrderRefund struct {
	ID              int64  `json:"id"`
	Amount          string `json:"amount"`
	Reason          string `json:"reason"`
	RefundedPayment bool   `json:"refunded_payment" doc:"Money went back through the payment provider"`
	DateCreated     string `json:"date_created"`
}

type OrderNote struct {
	Kind   string            `json:"kind,omitempty" enum:"merchant_created,payment_recorded,company_deposit_received,company_deposit_returned,company_balance_received,shipment_deleted,shipment_reversed,status_changed,cancelled,shipment_created,shipment_updated,refund_recorded,refund_requested,external_refund,order_placed,refund_settled,dispute_reviewed,payment_captured,stock_reserved,payment_shortfall,awaiting_funds,payment_received,payment_abandoned,payment_failed,payment_method,gift_shortfalls,withdrawal_received"`
	Params map[string]string `json:"params,omitempty"`

	ID           int64  `json:"id"`
	Author       string `json:"author"`
	Text         string `json:"text" doc:"Plain text"`
	CustomerNote bool   `json:"customer_note" doc:"Shown to the customer"`
	DateCreated  string `json:"date_created"`
	// Email names the copy kept on this note when it records an email the platform sent
	// (order-operations.md "Order emails in the timeline"); read it with GET …/emails/{note_id}.
	Email *NoteEmail `json:"email,omitempty"`
}

// NoteEmail is a sent email's envelope; its HTML is read separately.
type NoteEmail struct {
	Template string   `json:"template"`
	To       []string `json:"to"`
	Bcc      []string `json:"bcc"`
	Subject  string   `json:"subject"`
}

type ServiceRequest struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Reason    string `json:"reason"`
	Status    string `json:"status"`
	Response  string `json:"response"`
	CreatedAt string `json:"created_at"`
}

type StockAllocation struct {
	ProductID    int64  `json:"product_id"`
	LocationID   int64  `json:"location_id"`
	LocationName string `json:"location_name"`
	Quantity     int    `json:"quantity"`
	Restored     int    `json:"restored,omitempty"`
}

// FulfillmentLine is one line of an order's routing plan (inventory-operations.md "Order plan"):
// quantity of an item's stock owner at a location, 0 being Unassigned; backorder marks a shortfall.
type FulfillmentLine struct {
	ItemID     int64 `json:"item_id"`
	OwnerID    int64 `json:"owner_id"`
	LocationID int64 `json:"location_id"`
	Quantity   int   `json:"quantity"`
	Backorder  bool  `json:"backorder"`
}

// PickupRecipient is the delivery contact and address the shopper typed for a pickup order: the carrier notifies
// this person (pickup-points.md "Public order read and the label").
type PickupRecipient struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Company   string `json:"company"`
	Address1  string `json:"address_1"`
	Address2  string `json:"address_2"`
	City      string `json:"city"`
	State     string `json:"state"`
	Postcode  string `json:"postcode"`
	Country   string `json:"country"`
	Phone     string `json:"phone"`
}

// PickupPoint is the carrier pickup point an order ships to (pickup-points.md).
type PickupPoint struct {
	Provider    string          `json:"provider"`
	ID          string          `json:"id"`
	Carrier     string          `json:"carrier"`
	CarrierName string          `json:"carrier_name"`
	Name        string          `json:"name"`
	Type        string          `json:"type" enum:"locker,shop,post_office,depot"`
	Street      string          `json:"street"`
	HouseNumber string          `json:"house_number"`
	Postcode    string          `json:"postcode"`
	City        string          `json:"city"`
	Country     string          `json:"country"`
	PostNumber  string          `json:"post_number" doc:"The shopper's customer number at the carrier (DHL Postnummer); empty when not given"`
	Recipient   PickupRecipient `json:"recipient"`
	// PendingAddress is an address saved after payment from a page opened before it, not applied; nil without one.
	PendingAddress *PickupRecipient `json:"pending_address,omitempty"`
}

// pickupPoint reads the order's stored point leniently: anything but a point with an ID is none.
func pickupPoint(raw []byte) *PickupPoint {
	var p PickupPoint
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil || p.ID == "" {
		return nil
	}
	return &p
}

type Order struct {
	Business *business.BusinessPurchase `json:"business,omitempty"`
	// PaymentAttention lists the open payment situations the merchant must decide (payment-attention.md), oldest first.
	PaymentAttention []PaymentAttention `json:"payment_attention,omitempty"`
	// PickupPoint is set for an order shipping to a carrier pickup point; its shipping address is that point.
	PickupPoint          *PickupPoint          `json:"pickup_point,omitempty"`
	ServiceRequests      []ServiceRequest      `json:"service_requests,omitempty"`
	MarketID             string                `json:"market_id,omitempty"`
	StockAllocations     []StockAllocation     `json:"stock_allocations,omitempty" doc:"Orders placed before routing"`
	FulfillmentPlan      []FulfillmentLine     `json:"fulfillment_plan,omitempty" doc:"Where each line ships from"`
	LocationNeeded       bool                  `json:"location_needed,omitempty" doc:"Deducted from Unassigned without a destination; the merchant picks a location"`
	FulfillmentLocations []FulfillmentLocation `json:"fulfillment_locations" doc:"Where the order ships from, in plan order; empty for an order without a plan"`
	LocationVersion      string                `json:"location_version,omitempty" doc:"Send as expected_version when changing locations"`
	ManualDraft          bool                  `json:"manual_draft"`
	ID                   int64                 `json:"id"`
	Number               string                `json:"number"`
	Status               string                `json:"status"`
	Currency             string                `json:"currency"`
	CurrencyScale        int                   `json:"currency_scale" doc:"Decimal places frozen on the original order, including zero for whole-unit currencies."`
	CurrencySymbol       string                `json:"currency_symbol"`
	PricesIncludeTax     bool                  `json:"prices_include_tax" doc:"The customer reads the order with tax in its amounts: the basis the cart was shown on, or the one the store shows a cart on for an order the merchant wrote. Amounts here stay net with their tax beside them."`
	CustomerID           int64                 `json:"customer_id" doc:"Customer profile ID, or zero without a linked profile"`
	ProfileEmail         string                `json:"-"`
	CustomerPageID       string                `json:"customer_page_id,omitempty" doc:"URL identifier for the linked profile. Requires customers.read and a profile email."`
	CustomerNote         string                `json:"customer_note" doc:"What the customer wrote at checkout"`
	Billing              OrderAddress          `json:"billing"`
	Shipping             OrderAddress          `json:"shipping"`
	PaymentMethod        string                `json:"payment_method"`
	PaymentMethodTitle   string                `json:"payment_method_title"`
	TransactionID        string                `json:"transaction_id"`
	CreatedVia           string                `json:"created_via"`
	LineItems            []LineItem            `json:"line_items"`
	ShippingLines        []ShippingLine        `json:"shipping_lines"`
	FeeLines             []FeeLine             `json:"fee_lines"`
	CouponLines          []CouponLine          `json:"coupon_lines"`
	Subtotal             string                `json:"subtotal"`
	DiscountTotal        string                `json:"discount_total"`
	ShippingTotal        string                `json:"shipping_total"`
	TotalTax             string                `json:"total_tax"`
	Total                string                `json:"total"`
	TotalRefunded        string                `json:"total_refunded"`
	Refunds              []OrderRefund         `json:"refunds"`
	Shipments            []Shipment            `json:"shipments"`
	// CompletionUnconfirmed stays false: a shipment and the completion it asks for commit together.
	CompletionUnconfirmed bool        `json:"completion_unconfirmed,omitempty" doc:"true when the shipment was created but marking the order completed was not confirmed"`
	ShipmentsAvailable    bool        `json:"shipments_available" doc:"Whether the store can record shipments; always true"`
	FulfillmentStatus     string      `json:"fulfillment_status" enum:"no_fulfillments,unfulfilled,partially_fulfilled,fulfilled" doc:"What the order's shipments cover of what it has to ship"`
	Notes                 []OrderNote `json:"notes"`
	DateCreated           string      `json:"date_created"`
	DatePaid              string      `json:"date_paid,omitempty"`
	DateCompleted         string      `json:"date_completed,omitempty"`
	DateModified          string      `json:"date_modified" doc:"GMT, for display"`
}

// gmt is the API's order time: GMT without a zone.
func gmt(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05") }

func rat(v string) *big.Rat {
	r, ok := new(big.Rat).SetString(v)
	if !ok {
		return new(big.Rat)
	}
	return r
}

// amount writes a stored decimal with at least the currency's decimals and no trailing zeros
// beyond them: 12.340000 at two decimals is 12.34, a line's exact net 8.264463 stays whole.
func amount(v string, decimals int) string {
	out := rat(v).FloatString(6)
	keep := len(out) - 6 + decimals
	for len(out) > keep && out[len(out)-1] == '0' {
		out = out[:len(out)-1]
	}
	return strings.TrimSuffix(out, ".")
}

// decimal is a stored amount as the database takes it.
func decimal(r *big.Rat) string { return r.FloatString(6) }

// minor is a decimal amount in the currency's minor units; ok is false when it is not a whole number of them.
func minor(v string, decimals int) (int64, bool) {
	r, ok := new(big.Rat).SetString(v)
	if !ok {
		return 0, false
	}
	r.Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)))
	if !r.IsInt() || !r.Num().IsInt64() {
		return 0, false
	}
	return r.Num().Int64(), true
}

// scaled is n scaled down by places decimal places.
func scaled(n int64, places int) *big.Rat {
	return new(big.Rat).SetFrac(big.NewInt(n), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(places)), nil))
}

// SumDecimal adds decimal strings exactly, keeping the most decimals seen
// (at least 2). Empty and malformed values count as 0.
func SumDecimal(values ...string) string {
	sum := new(big.Rat)
	places := 2
	for _, v := range values {
		r, ok := new(big.Rat).SetString(v)
		if !ok {
			continue
		}
		if i := strings.IndexByte(v, '.'); i >= 0 && len(v)-i-1 > places {
			places = len(v) - i - 1
		}
		sum.Add(sum, r)
	}
	return sum.FloatString(places)
}

// Share is value × part ÷ whole, rounded to 4 places, for splitting a line's
// totals over a partial quantity.
func Share(value string, part, whole int) string {
	r, ok := new(big.Rat).SetString(value)
	if !ok || whole == 0 {
		return "0"
	}
	r.Mul(r, big.NewRat(int64(part), int64(whole)))
	return r.FloatString(4)
}

// UnitPrice is what one unit of the line cost after discounts, excluding tax:
// its total over its quantity, at most four decimals.
func UnitPrice(l LineItem) string {
	total, err := strconv.ParseFloat(strings.TrimSpace(l.Total), 64)
	if err != nil || l.Quantity <= 0 {
		return ""
	}
	v := math.Round(total/float64(l.Quantity)*10000) / 10000
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func address(raw []byte) OrderAddress {
	var a OrderAddress
	_ = json.Unmarshal(raw, &a)
	return a
}
