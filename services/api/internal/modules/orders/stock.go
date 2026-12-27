package orders

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
)

var errInventoryLocked = refuse(409, "merqa_inventory_locked", "Inventory updates are disabled in Settings.")

// Each stock writer checks the setting in its transaction after locking any
// existing order and replaying completed requests, before locking balances.
func lockInventoryForWrite(ctx context.Context, q *sqlc.Queries) error {
	locked, err := q.AdminLockInventoryPolicy(ctx)
	if err != nil {
		return err
	}
	if locked {
		return errInventoryLocked
	}
	return nil
}

// units is a quantity at one balance: one stock owner at one location.
type units struct {
	Owner    int64 `json:"owner_id"`
	Location int64 `json:"location_id"`
	Quantity int64 `json:"quantity"`
}

// movement is one balance change as the stock ledger records it.
type movement struct {
	Owner      int64 `json:"owner_id"`
	Location   int64 `json:"location_id"`
	Before     int64 `json:"before_balance"`
	After      int64 `json:"after_balance"`
	OwnerTotal int64 `json:"owner_total"`
	Delta      int64 `json:"delta"`
}

// add counts quantity at a balance once however many lines name it.
func add(list []units, owner, location, quantity int64) []units {
	i := slices.IndexFunc(list, func(u units) bool { return u.Owner == owner && u.Location == location })
	if i < 0 {
		return append(list, units{Owner: owner, Location: location, Quantity: quantity})
	}
	list[i].Quantity += quantity
	return list
}

func owners(list []units) []int64 {
	var out []int64
	for _, u := range list {
		if !slices.Contains(out, u.Owner) {
			out = append(out, u.Owner)
		}
	}
	return out
}

// journal writes balance changes to the stock ledger with each owner's new total.
func journal(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, store uuid.UUID, reason string, order int64, moves []movement) error {
	if len(moves) == 0 {
		return nil
	}
	var ids []int64
	for _, m := range moves {
		ids = append(ids, m.Owner)
	}
	totals, err := q.AdminOwnerStockTotals(ctx, ids)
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
	if err := platformevents.Publish(ctx, tx, "inventory.changed", 0, ids...); err != nil {
		return err
	}
	return q.AdminInsertStockMovements(ctx, sqlc.AdminInsertStockMovementsParams{Reason: reason, ReferenceID: ref(order), Movements: raw})
}

// restock gives back wanted units per line to the balances the order's plan took them from, behind the
// order's lock. A line gives back no more than it still holds out of stock, so units already returned
// (an earlier restocked refund, a cancellation) are never returned twice.
func (s *Service) restock(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, wanted map[int64]int, reason string) error {
	if o.RestockPending != "" {
		return restockPending()
	}
	if err := lockInventoryForWrite(ctx, q); err != nil {
		return err
	}
	return s.restockAt(ctx, tx, q, o, wanted, reason, nil)
}

func restockPending() error {
	return refuse(409, "stock_unavailable", "Resolve the confirmed refund’s pending inventory adjustment before changing this order’s stock.")
}

func (s *Service) restockAt(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, wanted map[int64]int, reason string, source map[int64]int64) error {
	missing := refuse(409, "stock_unavailable", "Review the original warehouse balances before restoring stock.")
	plan, err := q.AdminOrderPlan(ctx, o.ID)
	if err != nil {
		return err
	}
	var returned []units
	var released []shippedItem
	for _, l := range o.lines {
		give := min(wanted[l.ID], int(l.DeductedQty))
		if give <= 0 {
			continue
		}
		planned := 0
		for _, p := range plan {
			if p.LineID == l.ID && p.OwnerID > 0 && p.LocationID > 0 && !p.Backorder {
				planned += int(p.Quantity)
			}
		}
		// Account for prior receipts at their actual source before allocating
		// unlocated adjustments (manual refunds or cancellation).
		gone, given := planned-int(l.DeductedQty), 0
		if gone < 0 {
			return missing
		}
		already := map[int64]int{}
		for _, r := range o.returns {
			if r.LineID != l.ID || !r.FulfillmentID.Valid {
				continue
			}
			for _, f := range o.fulfillments {
				if f.ID == r.FulfillmentID.Bytes && f.LocationID.Valid {
					n := min(gone, int(r.ReceivedQty))
					already[f.LocationID.Int64] += n
					gone -= n
				}
			}
		}
		for _, p := range plan {
			if p.LineID != l.ID || p.OwnerID <= 0 || p.LocationID <= 0 || p.Backorder || given == give {
				continue
			}
			here := int(p.Quantity)
			known := min(here, already[p.LocationID])
			here -= known
			already[p.LocationID] -= known
			if skip := min(gone, here); skip > 0 {
				gone -= skip
				here -= skip
			}
			if source[l.ID] != 0 && source[l.ID] != p.LocationID {
				continue
			}
			if take := min(here, give-given); take > 0 {
				returned = add(returned, p.OwnerID, p.LocationID, int64(take))
				given += take
			}
		}
		if given != give {
			return missing
		}
		if given > 0 {
			released = append(released, shippedItem{LineID: l.ID, Quantity: given})
		}
	}
	if len(returned) == 0 {
		return nil
	}
	if err := postRestock(ctx, tx, q, o, reason, returned); err != nil {
		return err
	}
	raw, err := json.Marshal(released)
	if err != nil {
		return err
	}
	return q.AdminReleaseDeducted(ctx, sqlc.AdminReleaseDeductedParams{OrderID: o.ID, Lines: raw})
}

// postRestock credits only the original balances. The caller releases the
// corresponding deductions in the same transaction after verifying all rows.
func postRestock(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, reason string, returned []units) error {
	missing := refuse(409, "stock_unavailable", "Review the original warehouse balances before restoring stock.")
	// Balances are locked in one order everywhere, so a restock and a checkout cannot deadlock.
	if err := q.AdminLockRestockBalances(ctx, owners(returned)); err != nil {
		return err
	}
	raw, err := json.Marshal(returned)
	if err != nil {
		return err
	}
	rows, err := q.AdminRestoreStock(ctx, raw)
	if err != nil {
		return err
	}
	if len(rows) != len(returned) {
		return missing
	}
	expected := make(map[[2]int64]int64, len(returned))
	for _, r := range returned {
		expected[[2]int64{r.Owner, r.Location}] = r.Quantity
	}
	moves := make([]movement, 0, len(rows))
	for _, r := range rows {
		key := [2]int64{r.OwnerID, r.LocationID}
		if qty, ok := expected[key]; !ok || r.AfterBalance-r.BeforeBalance != qty {
			return missing
		}
		delete(expected, key)
		moves = append(moves, movement{Owner: r.OwnerID, Location: r.LocationID, Before: r.BeforeBalance, After: r.AfterBalance, Delta: r.AfterBalance - r.BeforeBalance})
	}
	return journal(ctx, tx, q, o.store, reason, o.ID, moves)
}
