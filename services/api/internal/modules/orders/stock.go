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
		// The plan's first units went back first.
		gone, given := planned-int(l.DeductedQty), 0
		for _, p := range plan {
			if p.LineID != l.ID || p.OwnerID <= 0 || p.LocationID <= 0 || p.Backorder || given == give {
				continue
			}
			here := int(p.Quantity)
			if skip := min(gone, here); skip > 0 {
				gone -= skip
				here -= skip
			}
			if take := min(here, give-given); take > 0 {
				returned = add(returned, p.OwnerID, p.LocationID, int64(take))
				given += take
			}
		}
		if given > 0 {
			released = append(released, shippedItem{LineID: l.ID, Quantity: given})
		}
	}
	if len(returned) == 0 {
		return nil
	}
	// Balances are locked in one order everywhere, so a restock and a checkout cannot deadlock.
	if _, err := q.AdminLockStockBalances(ctx, owners(returned)); err != nil {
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
	moves := make([]movement, 0, len(rows))
	for _, r := range rows {
		moves = append(moves, movement{Owner: r.OwnerID, Location: r.LocationID, Before: r.BeforeBalance, After: r.AfterBalance, Delta: r.AfterBalance - r.BeforeBalance})
	}
	if err := journal(ctx, tx, q, o.store, reason, o.ID, moves); err != nil {
		return err
	}
	raw, err = json.Marshal(released)
	if err != nil {
		return err
	}
	return q.AdminReleaseDeducted(ctx, sqlc.AdminReleaseDeductedParams{OrderID: o.ID, Lines: raw})
}
