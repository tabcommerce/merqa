package orders

import (
	"context"
	"encoding/json"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// ERPPosition identifies the last row returned in modification order, including ties.
type ERPPosition struct {
	Updated time.Time
	ID      int64
}
type ERPQuery struct {
	Page, Size int
	Status     string
	After      time.Time
	Cursor     ERPPosition
}
type ERPPage struct {
	Orders []Order
	Total  int
	Next   ERPPosition
}

// ERPOrders reads a page and its native lines in a single read-only snapshot.
func (s *Service) ERPOrders(ctx context.Context, in ERPQuery) (ERPPage, error) {
	out := ERPPage{Orders: []Order{}}
	if in.Page < 1 || in.Page > 21474836 || in.Size < 1 || in.Size > 100 {
		return out, refuse(400, "rest_invalid_param", "Invalid page.")
	}
	after := stamp(in.After)
	upper := pgtype.Timestamptz{Valid: true, InfinityModifier: pgtype.Infinity}
	offset := (in.Page - 1) * in.Size
	if !in.Cursor.Updated.IsZero() {
		upper = stamp(in.Cursor.Updated)
		offset = 0
	}
	err := pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		total, err := q.ERPOrderTotal(ctx, sqlc.ERPOrderTotalParams{Status: in.Status, ModifiedAfter: after})
		if err != nil {
			return err
		}
		out.Total = int(total)
		rows, err := q.ERPOrderPage(ctx, sqlc.ERPOrderPageParams{ModifiedAfter: after, Status: in.Status, CursorTime: upper, CursorID: in.Cursor.ID, StartAt: int32(offset), Size: int32(in.Size + 1)})
		if err != nil || len(rows) == 0 {
			return err
		}
		if len(rows) > in.Size {
			rows = rows[:in.Size]
			last := rows[len(rows)-1]
			out.Next = ERPPosition{last.UpdatedAt, last.ID}
		}
		ids := make([]int64, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		heads, err := q.AdminOrdersByID(ctx, ids)
		if err != nil {
			return err
		}
		lines, err := q.AdminOrderLines(ctx, ids)
		if err != nil {
			return err
		}
		byID := make(map[int64]*Order, len(ids))
		decimals := make(map[int64]int, len(ids))
		for _, r := range heads {
			d := int(r.PriceDecimals)
			decimals[r.ID] = d
			byID[r.ID] = &Order{ID: r.ID, Number: r.Number, Status: r.OrderState, Currency: r.Currency, CurrencyScale: d, CustomerID: r.CustomerID, CustomerNote: r.CustomerNote, Total: amount(r.TotalAmount, d), TotalTax: amount(r.TaxTotal, d), ShippingTotal: amount(r.ShippingTotal, d), DiscountTotal: amount(r.DiscountTotal, d), PaymentMethod: r.PaymentMethod, PaymentMethodTitle: r.PaymentMethodTitle, Billing: address(r.BillingAddress), Shipping: address(r.ShippingAddress), DateCreated: gmt(r.CreatedAt), DateModified: gmt(r.UpdatedAt), LineItems: []LineItem{}}
		}
		for _, l := range lines {
			o := byID[l.OrderID]
			d := decimals[l.OrderID]
			o.LineItems = append(o.LineItems, LineItem{ID: l.ID, ProductID: l.ProductID, VariationID: l.VariantID, Name: lineName(l), SKU: l.Sku, Quantity: int(l.Quantity), Subtotal: amount(l.SubtotalNet, d), Total: amount(l.TotalNet, d), TotalTax: amount(l.TotalTax, d)})
		}
		for _, id := range ids {
			out.Orders = append(out.Orders, *byID[id])
		}
		return nil
	})
	return out, err
}

type PostedTax struct {
	RateID int64  `json:"rate_id" doc:"Zero for an unattributed posting"`
	Name   string `json:"name"`
	Total  string `json:"total"`
}

// PostedOrder reads the header and its allocations at the same revision.
func (s *Service) PostedOrder(ctx context.Context, store uuid.UUID, id int64) (Order, []PostedTax, error) {
	var order Order
	var taxes []PostedTax
	err := pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		o, err := load(ctx, q, store, id)
		if err != nil {
			return err
		}
		order, err = o.detail(ctx, q, store)
		if err != nil {
			return err
		}
		taxes = o.postedTaxes()
		return nil
	})
	return order, taxes, err
}

// Aggregate only the stored after-discount amounts. A manual charge may
// have an explicit tax and no rate, and imports may lack snapshots entirely.
func (o *record) postedTaxes() []PostedTax {
	totals := map[int64]*big.Rat{}
	names := map[int64]string{}
	add := func(id int64, name, value string) {
		if totals[id] == nil {
			totals[id] = new(big.Rat)
		}
		totals[id].Add(totals[id], rat(value))
		if name != "" {
			names[id] = name
		}
	}
	for _, line := range o.lines {
		var rates []PostedTax
		if json.Unmarshal(line.TaxesByRate, &rates) != nil || len(rates) == 0 {
			add(0, "", line.TotalTax)
			continue
		}
		for _, r := range rates {
			add(r.RateID, r.Name, r.Total)
		}
	}
	for _, line := range o.shipping {
		var rates map[string]string
		if json.Unmarshal(line.TaxesByRate, &rates) != nil || len(rates) == 0 {
			add(0, "", line.Tax)
			continue
		}
		for key, value := range rates {
			id, err := strconv.ParseInt(key, 10, 64)
			if err != nil {
				id = 0
			}
			add(id, "", value)
		}
	}
	d := o.decimals()
	out := make([]PostedTax, 0, len(totals))
	sum := new(big.Rat)
	for _, id := range slices.Sorted(maps.Keys(totals)) {
		v := totals[id].FloatString(d)
		if rat(v).Sign() == 0 {
			continue
		}
		sum.Add(sum, rat(v))
		out = append(out, PostedTax{RateID: id, Name: names[id], Total: v})
	}
	// Per-line snapshots can have sub-minor precision. If their displayed
	// split would disagree with the posting, never manufacture a balancing tax.
	if sum.Cmp(rat(o.TaxTotal)) != 0 {
		return []PostedTax{{Total: amount(o.TaxTotal, d)}}
	}
	return out
}
