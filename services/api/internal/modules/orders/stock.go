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

func restockPending() error {
	return refuse(409, "stock_unavailable", "Resolve the confirmed refund’s pending inventory adjustment before changing this order’s stock.")
}

// A warehouse deduction belongs to an order line and its original location.
// The order lock protects both the plan and the receipt dispositions. Neither
// a backorder nor a receipt classified as other ever consumes physical stock.
type warehouseDeductions struct {
	locations  map[uuid.UUID]int64
	lines      map[int64]map[int64]units
	unresolved map[int64]bool
	held       bool
}

func (o *record) deductions(plan []sqlc.AdminOrderPlanRow) warehouseDeductions {
	d := warehouseDeductions{
		locations:  make(map[uuid.UUID]int64),
		lines:      make(map[int64]map[int64]units),
		unresolved: make(map[int64]bool),
		held:       o.StockState == "reduced" || o.StockState == "deducted",
	}
	for _, f := range o.fulfillments {
		if f.LocationID.Valid {
			d.locations[f.ID] = f.LocationID.Int64
		}
	}
	for _, p := range plan {
		if p.OwnerID <= 0 || p.LocationID <= 0 {
			continue
		}
		if d.lines[p.LineID] == nil {
			d.lines[p.LineID] = make(map[int64]units)
		}
		u := d.lines[p.LineID][p.LocationID]
		if u.Owner != 0 && u.Owner != p.OwnerID {
			d.unresolved[p.LineID] = true
		}
		u.Owner, u.Location = p.OwnerID, p.LocationID
		// A backorder-only location is a known source with zero deductions.
		if !p.Backorder {
			u.Quantity += int64(plannedCapacity(p)) - int64(p.RefundShipped)
		}
		d.lines[p.LineID][p.LocationID] = u
	}
	for _, r := range o.returns {
		consumed := int64(r.RestockedQty) + int64(r.DamagedQty)
		if consumed == 0 {
			continue
		}
		loc := d.locations[r.FulfillmentID.Bytes]
		u, ok := d.lines[r.LineID][loc]
		if !r.FulfillmentID.Valid || !ok || u.Quantity < consumed {
			d.unresolved[r.LineID] = true
			continue
		}
		u.Quantity -= consumed
		d.lines[r.LineID][loc] = u
	}
	return d
}

// The line total checks the source breakdown. It cannot choose a warehouse.
func (d warehouseDeductions) remaining(line *sqlc.AdminOrderLinesRow) (map[int64]units, error) {
	if d.unresolved[line.ID] {
		return nil, missingDeduction()
	}
	if line.DeductedQty == 0 && !d.held {
		return nil, nil
	}
	rows := d.lines[line.ID]
	var total int64
	for _, u := range rows {
		total += u.Quantity
	}
	if total != int64(line.DeductedQty) {
		return nil, missingDeduction()
	}
	return rows, nil
}

func (d warehouseDeductions) forReceipt(line *sqlc.AdminOrderLinesRow, r sqlc.AdminOrderReturnLinesRow) (units, error) {
	rows, err := d.remaining(line)
	if err != nil || line.DeductedQty == 0 {
		return units{}, err
	}
	u, ok := rows[d.locations[r.FulfillmentID.Bytes]]
	if !r.FulfillmentID.Valid || !ok {
		return units{}, missingDeduction()
	}
	return u, nil
}

func missingDeduction() error {
	return refuse(409, "stock_unavailable", "Review the original warehouse deductions before changing stock.")
}

// Cancelling an unshipped order restores all remaining physical deductions.
func restockCancellation(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record) error {
	if o.RestockPending != "" {
		return restockPending()
	}
	plan, err := q.AdminOrderPlan(ctx, o.ID)
	if err != nil {
		return err
	}
	d := o.deductions(plan)
	var credits []units
	var released []shippedItem
	for i := range o.lines {
		line := &o.lines[i]
		if line.DeductedQty <= 0 {
			continue
		}
		rows, err := d.remaining(line)
		if err != nil {
			return err
		}
		released = append(released, shippedItem{LineID: line.ID, Quantity: int(line.DeductedQty)})
		for _, u := range rows {
			if u.Quantity > 0 {
				credits = add(credits, u.Owner, u.Location, u.Quantity)
			}
		}
	}
	return releaseStock(ctx, tx, q, o, "order_cancelled", credits, released)
}

// Restocks and damage release deductions together. Only credited units
// produce a balance change and a movement.
func releaseStock(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, reason string, credits []units, released []shippedItem) error {
	if len(released) == 0 {
		return nil
	}
	if err := lockInventoryForWrite(ctx, q); err != nil {
		return err
	}
	if len(credits) > 0 {
		if err := postRestock(ctx, tx, q, o, reason, credits); err != nil {
			return err
		}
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
