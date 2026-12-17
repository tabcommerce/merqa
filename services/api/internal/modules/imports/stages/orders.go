package stages

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/modules/stores"
)

// Woo's DB reader returns numeric columns as either strings or JSON numbers.
var historicalAmount = regexp.MustCompile(`^-?[0-9]{1,14}(\.[0-9]{1,6}0*)?$`)
var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

type wooOrderItem struct {
	Type, Name        string
	Product           json.Number `json:"product_id"`
	Variant           json.Number `json:"variation_id"`
	Qty, Cost         json.Number
	Subtotal          json.Number `json:"line_subtotal"`
	Net               json.Number `json:"line_total"`
	SubtotalTax       json.Number `json:"line_subtotal_tax"`
	Tax               json.Number `json:"line_tax"`
	FreightTax        json.Number `json:"total_tax"`
	Discount          json.Number `json:"discount_amount"`
	DiscountTax       json.Number `json:"discount_amount_tax"`
	TaxAmount         json.Number `json:"tax_amount"`
	ShippingTaxAmount json.Number `json:"shipping_tax_amount"`
}

// WriteOrder maps original amounts and timestamps without invoking checkout or recalculating prices.
// Removed catalog items retain their line snapshots without a link to another native object.
func WriteOrder(ctx context.Context, tx pgx.Tx, target, customer int64, raw json.RawMessage, lookup func(string, int64) (int64, error)) (int64, error) {
	return writeOrder(ctx, tx, target, customer, raw, lookup, false)
}

func WriteShopifyOrder(ctx context.Context, tx pgx.Tx, target, customer int64, raw json.RawMessage, lookup func(string, int64) (int64, error)) (int64, error) {
	return writeOrder(ctx, tx, target, customer, raw, lookup, true)
}

func writeOrder(ctx context.Context, tx pgx.Tx, target, customer int64, raw json.RawMessage, lookup func(string, int64) (int64, error), shopify bool) (int64, error) {
	var item struct {
		Funds             string
		Number            string
		Status, Currency  string
		Total             json.Number
		TotalTax          json.Number `json:"total_tax"`
		ItemTax           json.Number `json:"item_tax"`
		Discount          json.Number `json:"discount_total"`
		DiscountTax       json.Number `json:"discount_tax"`
		Freight           json.Number `json:"shipping_total"`
		FreightTax        json.Number `json:"shipping_tax"`
		Created           string      `json:"created_at"`
		Completed         string      `json:"completed_at"`
		Billing, Shipping json.RawMessage
		Items             []wooOrderItem
		Refunds           []struct {
			Amount  json.Number
			Created string `json:"created_at"`
		}
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		return 0, err
	}
	if !currencyCode.MatchString(item.Currency) || !historicalAmount.MatchString(item.Total.String()) {
		return 0, errors.New("invalid source order total")
	}
	at, err := time.Parse(time.DateTime, item.Created)
	if err != nil {
		return 0, err
	}
	h := orders.HistoricalOrder{Number: item.Number, State: strings.TrimPrefix(item.Status, "wc-"), Currency: item.Currency, Billing: item.Billing, Shipping: item.Shipping, Created: at, Total: item.Total.String(), Funds: "unpaid"}
	if customer > 0 {
		h.CustomerID = &customer
	}
	if item.Completed != "" {
		v, e := time.Parse(time.DateTime, item.Completed)
		if e != nil {
			return 0, e
		}
		h.Completed = &v
	}
	switch h.State {
	case "completed", "processing":
		h.Funds = "paid"
	case "refunded":
		h.Funds = "refunded"
	}
	_, fraction, _ := strings.Cut(h.Total, ".")
	h.Decimals = min(6, len(fraction))
	if shopify {
		h.Shopify = true
		h.Funds = item.Funds
		// Shopify may serialize whole amounts as "20.0" in any currency.
		// Keep additional significant places when the historical total needs them.
		h.Decimals = max(int(stores.CurrencyDecimals(h.Currency)), len(strings.TrimRight(fraction, "0")))
	}
	var invalid bool
	money := func(n json.Number) string {
		if n == "" {
			return "0"
		}
		if !historicalAmount.MatchString(n.String()) {
			invalid = true
			return "0"
		}
		return n.String()
	}
	link := func(resource string, n json.Number) (*int64, error) {
		if n == "" || n == "0" {
			return nil, nil
		}
		id, e := n.Int64()
		if e != nil || id < 1 || lookup == nil {
			return nil, errors.New("invalid source order catalog reference")
		}
		mapped, e := lookup(resource, id)
		if mapped == 0 {
			return nil, e
		}
		return &mapped, e
	}
	var taxRows []string
	var subtotal, tax, discount, discountTax, freight, freightTax, refunds []string
	for i, l := range item.Items {
		switch l.Type {
		case "line_item":
			qty, e := l.Qty.Int64()
			if e != nil || qty <= 0 {
				return 0, errors.New("invalid historical order quantity")
			}
			product, e := link("products", l.Product)
			if e != nil {
				return 0, e
			}
			variant, e := link("variations", l.Variant)
			if e != nil {
				return 0, e
			}
			base, net := money(l.Subtotal), money(l.Net)
			unit, _ := new(big.Rat).SetString(base)
			unit.Quo(unit, big.NewRat(qty, 1))
			h.Lines = append(h.Lines, orders.HistoricalLine{ProductID: product, VariantID: variant, Position: i, Title: l.Name, Quantity: qty, UnitPrice: unit.FloatString(6), Subtotal: base, Net: net, Tax: money(l.Tax), SubtotalTax: money(l.SubtotalTax)})
			subtotal = append(subtotal, base)
			tax = append(tax, money(l.Tax))
		case "coupon":
			d, dt := money(l.Discount), money(l.DiscountTax)
			h.Coupons = append(h.Coupons, orders.HistoricalCoupon{Code: l.Name, Amount: d, Tax: dt})
			discount = append(discount, d)
			discountTax = append(discountTax, dt)
		case "shipping":
			amount, t := money(l.Cost), money(l.FreightTax)
			h.Deliveries = append(h.Deliveries, orders.HistoricalDelivery{Position: i, Title: l.Name, Amount: amount, Tax: t})
			freight = append(freight, amount)
			freightTax = append(freightTax, t)
			tax = append(tax, t)
		case "fee":
			amount, t := money(l.Net), money(l.Tax)
			h.Lines = append(h.Lines, orders.HistoricalLine{Position: i, Title: l.Name, Quantity: 1, Virtual: true, UnitPrice: amount, Subtotal: amount, Net: amount, SubtotalTax: t, Tax: t})
			tax = append(tax, money(l.Tax))
		case "tax":
			taxRows = append(taxRows, money(l.TaxAmount), money(l.ShippingTaxAmount))
		default:
			return 0, errors.New("unknown source order item")
		}
	}
	for _, r := range item.Refunds {
		if r.Amount == "" {
			return 0, errors.New("missing historical refund amount")
		}
		amount := money(r.Amount)
		refunds = append(refunds, amount)
		if r.Created != "" {
			at, err := time.Parse(time.DateTime, r.Created)
			if err != nil {
				return 0, err
			}
			h.Refunds = append(h.Refunds, orders.HistoricalRefund{Amount: amount, Created: at})
		}
	}
	if invalid {
		return 0, errors.New("invalid historical order amount")
	}
	h.Subtotal, h.Tax = orders.SumDecimal(subtotal...), orders.SumDecimal(tax...)
	h.Discount, h.DiscountTax = orders.SumDecimal(discount...), orders.SumDecimal(discountTax...)
	h.Freight, h.FreightTax = orders.SumDecimal(freight...), orders.SumDecimal(freightTax...)
	h.Refunded = orders.SumDecimal(refunds...)
	// HPOS stores total tax directly. CPT stores item and shipping tax separately.
	// Recorded header amounts take precedence over line breakdowns, including explicit zero.
	for _, field := range []struct {
		source json.Number
		dest   *string
	}{{item.Discount, &h.Discount}, {item.DiscountTax, &h.DiscountTax}, {item.Freight, &h.Freight}, {item.FreightTax, &h.FreightTax}} {
		if field.source != "" {
			*field.dest = money(field.source)
		}
	}
	switch {
	case item.TotalTax != "":
		h.Tax = money(item.TotalTax)
	case item.ItemTax != "":
		h.Tax = orders.SumDecimal(money(item.ItemTax), h.FreightTax)
	case len(taxRows) > 0:
		h.Tax = orders.SumDecimal(taxRows...)
	}
	if invalid {
		return 0, errors.New("invalid historical order header amount")
	}
	return orders.ImportHistoricalOrder(ctx, tx, target, h)
}
