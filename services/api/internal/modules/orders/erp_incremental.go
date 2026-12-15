package orders

import (
	"context"
	"math"
	"strings"
	"time"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// ChangeWindow is (After, Through], resumed strictly after the last returned pair.
type ChangeWindow struct {
	After, Through time.Time
	Last           ERPPosition
	Status         string
	Size           int
}

type Change struct {
	OrderSummary
	Updated time.Time
}

// A fixed lag cannot fence transactions that use now() and commit late.
// Take a fresh statement snapshot *after* observing active transactions.
// With a different database role PostgreSQL hides xact_start, so check that
// the exact virtual transaction ended before issuing any checkpoint.
func changeCeiling(ctx context.Context, q *sqlc.Queries, after, apiStart time.Time) (time.Time, error) {
	fences, err := q.ERPWindowFence(ctx)
	if err != nil {
		return time.Time{}, err
	}
	upper := fences[0].Observed.Time
	if after.After(upper) {
		return time.Time{}, refuse(422, "invalid_request", "updated_after must not be in the future")
	}
	// API writes can use the Go clock inside their transaction. Sampling
	// before the database statement bounds a constant offset between hosts,
	// including time spent waiting for a connection. Leave the boundary
	// microsecond for the next window, even if a clock tick is shared.
	lag := max(upper.Sub(apiStart.Truncate(time.Microsecond)), 0)
	var hidden []string
	for _, f := range fences {
		if f.Ceiling.Time.Before(upper) {
			upper = f.Ceiling.Time
		}
		if f.Hidden != "" {
			hidden = append(hidden, f.Hidden)
		}
	}
	if len(hidden) > 0 {
		pending, err := q.ERPWindowRecheck(ctx, hidden)
		if err != nil {
			return time.Time{}, err
		}
		for _, f := range pending {
			if f.Hidden {
				return time.Time{}, refuse(503, "orders_unavailable", "Retry the same order window.")
			}
			if f.Ceiling.Time.Before(upper) {
				upper = f.Ceiling.Time
			}
		}
	}
	upper = upper.Add(-lag - time.Microsecond)
	if upper.Before(after) {
		upper = after
	}
	return upper, nil
}

type ChangePage struct {
	Items   []Change
	Through time.Time
	Next    ERPPosition
}

func (s *Service) Changes(ctx context.Context, w ChangeWindow) (ChangePage, error) {
	q := sqlc.New(s.deps.DB)
	if w.Through.IsZero() {
		upper, err := changeCeiling(ctx, q, w.After, s.now())
		if err != nil {
			return ChangePage{}, err
		}
		w.Through = upper
		w.Last = ERPPosition{Updated: w.After, ID: math.MaxInt64}
	}
	// Bound rows examined before filtering, even for an absent status.
	// Resume after the last examined candidate, including skipped drafts.
	batch := max(w.Size, 32)
	rows, err := q.ERPIncrementalOrders(ctx, sqlc.ERPIncrementalOrdersParams{
		Since: stamp(w.Last.Updated), LastID: w.Last.ID, Ceiling: stamp(w.Through), PageSize: int32(batch + 1)})
	if err != nil {
		return ChangePage{}, err
	}
	page := ChangePage{Items: make([]Change, 0, w.Size), Through: w.Through}
	var last ERPPosition
	for i, r := range rows {
		matches := r.OrderState != "checkout-draft" && (w.Status == "" || r.OrderState == w.Status)
		if i == batch || (matches && len(page.Items) == w.Size) {
			page.Next = last
			break
		}
		last = ERPPosition{Updated: r.UpdatedAt, ID: r.ID}
		if !matches {
			continue
		}
		b := address(r.BillingAddress)
		page.Items = append(page.Items, Change{Updated: r.UpdatedAt, OrderSummary: OrderSummary{
			ID: r.ID, Number: r.Number, Status: r.OrderState, Currency: r.Currency, Total: amount(r.TotalAmount, int(r.PriceDecimals)),
			CustomerName: strings.TrimSpace(b.FirstName + " " + b.LastName), CustomerEmail: b.Email, ItemsCount: int(r.ItemCount),
			DateCreated: gmt(r.CreatedAt), DateModified: gmt(r.UpdatedAt)}})
	}
	return page, nil
}
