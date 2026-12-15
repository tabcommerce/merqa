package orders

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type PostedRefund struct {
	ID          int64              `json:"id"`
	Currency    string             `json:"currency"`
	Amount      string             `json:"amount"`
	DateCreated time.Time          `json:"date_created"`
	Lines       []PostedAllocation `json:"lines"`
}
type PostedAllocation struct {
	LineID   int64  `json:"line_id"`
	Shipping bool   `json:"shipping"`
	Quantity int64  `json:"quantity"`
	Net      string `json:"net"`
	Tax      string `json:"tax"`
}

func (s *Service) PostedRefunds(ctx context.Context, id, last int64, limit int) ([]PostedRefund, error) {
	rows, err := sqlc.New(s.deps.DB).ERPPostedRefunds(ctx, sqlc.ERPPostedRefundsParams{OrderID: id, LastID: last, PageSize: int32(limit)})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	out := make([]PostedRefund, 0, len(rows))
	for _, r := range rows {
		if r.RefundID == 0 {
			continue
		}
		d := int(r.Decimals)
		lines, err := postedAllocations(r.Lines, r.ShippingLines, d)
		if err != nil {
			return nil, err
		}
		out = append(out, PostedRefund{ID: r.RefundID, Currency: r.Currency, Amount: amount(r.Amount, d), DateCreated: r.Posted.Time.UTC(), Lines: lines})
	}
	return out, nil
}

// Manual refunds persist decimal arrays. Payment confirmations persist a
// map of minor-unit allocations keyed by line ID (negative for shipping).
func postedAllocations(lines, shipping []byte, d int) ([]PostedAllocation, error) {
	out := []PostedAllocation{}
	if len(lines) > 0 && lines[0] == '{' {
		var entries map[int64]struct {
			Quantity int64           `json:"quantity"`
			Net      int64           `json:"net"`
			Taxes    map[int64]int64 `json:"taxes"`
		}
		if err := json.Unmarshal(lines, &entries); err != nil {
			return nil, err
		}
		for _, key := range slices.Sorted(maps.Keys(entries)) {
			e := entries[key]
			id := key
			if id < 0 {
				id = -id
			}
			var tax int64
			for _, n := range e.Taxes {
				tax += n
			}
			out = append(out, PostedAllocation{LineID: id, Shipping: key < 0, Quantity: e.Quantity, Net: scaled(e.Net, d).FloatString(d), Tax: scaled(tax, d).FloatString(d)})
		}
		slices.SortStableFunc(out, func(a, b PostedAllocation) int {
			if a.Shipping == b.Shipping {
				return 0
			}
			if a.Shipping {
				return 1
			}
			return -1
		})
		return out, nil
	}
	var items []refundedLine
	var charges []refundedShipping
	if err := json.Unmarshal(lines, &items); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(shipping, &charges); err != nil {
		return nil, err
	}
	for _, l := range items {
		out = append(out, PostedAllocation{LineID: l.LineID, Quantity: int64(l.Quantity), Net: amount(l.Net, d), Tax: amount(l.Tax, d)})
	}
	for _, l := range charges {
		out = append(out, PostedAllocation{LineID: l.LineID, Shipping: true, Net: amount(l.Net, d), Tax: amount(l.Tax, d)})
	}
	return out, nil
}
