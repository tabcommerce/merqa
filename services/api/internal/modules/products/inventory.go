package products

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/inventoryops"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/db"
)

// InventoryLevel is a stock quantity just written.
type InventoryLevel struct {
	ProductID   int64  `json:"product_id" doc:"The product or variation holding the stock"`
	Quantity    int    `json:"quantity"`
	StockStatus string `json:"stock_status" enum:"instock,outofstock,onbackorder"`
}

// SetInventory sets the quantity of a product, or of variationID when it is
// not 0, if it is still expected (PRD FR-05). A sale or another adjustment
// since the merchant read it fails with *adminerr.InventoryChangedError and
// nothing is written. Shared stock is adjusted on its owning parent.
func (s *Service) SetInventory(ctx context.Context, actor audit.Actor, productID, variationID int64, expected, quantity int) (InventoryLevel, error) {
	var level InventoryLevel
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		var err error
		var restated bool
		level, restated, err = adjustInventory(ctx, tx, actor.StoreID, productID, variationID, expected, quantity, 0)
		if err != nil || !restated {
			return err
		}
		return content.RecomputeProductMemberships(ctx, tx, actor.StoreID, productID)
	})
	write := audit.Write{
		Action: "inventory.set", ResourceType: "product", ResourceID: strconv.FormatInt(productID, 10),
		Request: map[string]any{"variation_id": variationID, "expected_quantity": expected, "quantity": quantity},
		Before:  map[string]any{"quantity": expected},
	}
	if err == nil {
		write.After = map[string]any{"quantity": level.Quantity, "stock_status": level.StockStatus}
	}
	s.deps.Audit.Record(ctx, actor, write, err)
	if err != nil {
		return InventoryLevel{}, err
	}
	return InventoryLevel(level), nil
}

// adjustInventory also reports whether the stock status changed. Collection
// rules read the status, never the quantity, so an adjustment that leaves the
// status alone leaves every membership alone.
func adjustInventory(ctx context.Context, tx pgx.Tx, store uuid.UUID, product, variant int64, expected, quantity int, loc int64) (InventoryLevel, bool, error) {
	q := sqlc.New(tx)
	var zero InventoryLevel
	if err := q.LockNativeCatalogWrites(ctx); err != nil {
		return zero, false, err
	}
	locked, err := q.NativeInventoryLocked(ctx)
	if err != nil {
		return zero, false, err
	}
	if locked {
		return zero, false, &adminerr.Error{Status: 409, Code: "merqa_inventory_locked", Message: "Inventory is locked."}
	}
	owner := product
	var managed bool
	var backorders, previous string
	if variant == 0 {
		row, e := q.LockInventoryProduct(ctx, product)
		managed, backorders, previous, err = row.Managed, row.Backorders, row.Status, e
	} else {
		owner = variant
		row, e := q.LockInventoryVariant(ctx, sqlc.LockInventoryVariantParams{ProductID: product, ID: variant})
		managed, backorders, previous, err = row.Managed, row.Backorders, row.Status, e
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return zero, false, ErrNotFound
	}
	if err != nil {
		return zero, false, err
	}
	if !managed {
		return zero, false, &adminerr.Error{Status: 409, Code: "merqa_v2_stock_disabled", Message: "The item does not manage its own stock."}
	}

	if err = q.InitializeUnassignedLocation(ctx); err != nil {
		return zero, false, err
	}
	if err = q.TouchNativeStockOwner(ctx, owner); err != nil {
		return zero, false, err
	}
	total, err := q.ReadNativeStockTotal(ctx, owner)
	if err != nil {
		return zero, false, err
	}
	if total != int64(expected) {
		return zero, false, &adminerr.InventoryChangedError{Current: int(total)}
	}
	if err = adjustBalance(ctx, q, owner, total, quantity, loc); err != nil {
		return zero, false, err
	}
	status := settledStockStatus(true, quantity, backorders, "")
	if variant == 0 {
		err = q.SetNativeProductStockStatus(ctx, sqlc.SetNativeProductStockStatusParams{ID: product, Status: status})
	} else {
		err = q.SetNativeVariantStockStatus(ctx, sqlc.SetNativeVariantStockStatusParams{ID: variant, Status: status})
	}
	if err == nil {
		err = publishStock(ctx, tx, store, product, variant)
	}
	return InventoryLevel{ProductID: owner, Quantity: quantity, StockStatus: status}, status != previous, err
}

func productLocation(ctx context.Context, q *sqlc.Queries) (int64, error) {
	if err := q.LockInventoryLocations(ctx); err != nil {
		return 0, err
	}
	id, err := q.DefaultProductLocation(ctx)
	if !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	if err = q.SeedSetupLocation(ctx); err != nil {
		return 0, err
	}
	return q.DefaultProductLocation(ctx)
}

func adjustBalance(ctx context.Context, q *sqlc.Queries, owner, total int64, quantity int, loc int64) error {
	levels, err := q.ReadStockStateQuantities(ctx, owner)
	if err != nil {
		return err
	}
	if levels.Reserved > 0 && int64(quantity) < levels.Reserved {
		return &adminerr.ConflictError{}
	}
	delta := int64(quantity) - total
	after, err := q.AdjustProductBalance(ctx, sqlc.AdjustProductBalanceParams{LocationID: loc, OwnerID: owner, Delta: delta})
	if platformdb.Raised(err, "named stock belongs to an active checkout") {
		return &adminerr.Error{Status: 409, Code: "below_holds", Message: "An active checkout holds this stock. Try again after checkout finishes."}
	}
	if err != nil {
		return err
	}
	before := after - delta
	if delta < math.MinInt32 || delta > math.MaxInt32 || quantity < math.MinInt32 || quantity > math.MaxInt32 || before < math.MinInt32 || before > math.MaxInt32 || after < math.MinInt32 || after > math.MaxInt32 {
		return errors.New("balance exceeds stock movement range")
	}
	if err := q.RecordProductAdjustment(ctx, sqlc.RecordProductAdjustmentParams{LocationID: loc, OwnerID: owner, BeforeQty: int32(before), AfterQty: int32(after), Total: int32(quantity), Delta: int32(delta)}); err != nil {
		return err
	}
	return nil
}

type StockState struct {
	ManageStock bool   `json:"manage_stock"`
	StockStatus string `json:"stock_status" enum:"instock,outofstock,onbackorder"`
	Quantity    *int   `json:"quantity" nullable:"true" minimum:"-1000000" maximum:"1000000"`
}

func (s *Service) SetStockState(ctx context.Context, actor audit.Actor, id, variation int64, expected, next StockState) (StockState, error) {
	if id < 1 || variation < 0 || !oneOf(expected.StockStatus, "instock", "outofstock", "onbackorder") || !oneOf(next.StockStatus, "instock", "outofstock", "onbackorder") || next.ManageStock != (next.Quantity != nil) {
		return StockState{}, catalogInvalid("Invalid stock state.")
	}
	store := actor.StoreID
	var result StockState
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		var err error
		result, err = changeStockState(ctx, tx, store, id, variation, func(old StockState) (StockState, error) {
			if !reflect.DeepEqual(old, expected) {
				return StockState{}, &adminerr.ConflictError{}
			}
			return next, nil
		})
		// The transition only runs from the expected state, so that is the status before.
		if err != nil || result.StockStatus == expected.StockStatus {
			return err
		}
		return content.RecomputeProductMemberships(ctx, tx, store, id)
	})
	s.deps.Audit.Record(ctx, actor, audit.Write{Action: "inventory.set_state", ResourceType: "product", ResourceID: strconv.FormatInt(id, 10), Request: map[string]any{"variation_id": variation, "expected_state": expected, "state": next}}, err)
	if err != nil {
		return StockState{}, err
	}
	return result, nil
}

func validStockStatus(status string) bool {
	return oneOf(status, "instock", "outofstock", "onbackorder")
}

// settledStockStatus is the status a product or variant is stored with; the
// column takes nothing else. An item that tracks its own stock has the status
// its quantity gives it. One that does not keeps the status asked for, and is
// in stock when none, or none the engine knows, was asked for.
func settledStockStatus(managed bool, quantity int, backorders, requested string) string {
	if managed {
		return inventoryops.TrackedStockStatus(quantity, backorders)
	}
	if validStockStatus(requested) {
		return requested
	}
	return "instock"
}

// The caller holds the catalog write lock for the transaction.
func changeStockState(ctx context.Context, tx pgx.Tx, store uuid.UUID, id, variation int64, transition func(StockState) (StockState, error)) (StockState, error) {
	q := sqlc.New(tx)
	if err := requireInventoryWritable(ctx, q, store); err != nil {
		return StockState{}, err
	}
	p, err := q.LockInventoryProduct(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return StockState{}, ErrNotFound
	}
	if err != nil {
		return StockState{}, err
	}
	owner, managed, status, backorders, version := id, p.Managed, p.Status, p.Backorders, p.Version
	if variation != 0 {
		v, err := q.LockInventoryVariant(ctx, sqlc.LockInventoryVariantParams{ProductID: id, ID: variation})
		if errors.Is(err, pgx.ErrNoRows) {
			return StockState{}, ErrNotFound
		}
		if err != nil {
			return StockState{}, err
		}
		owner, managed, status, backorders, version = variation, v.Managed, v.Status, v.Backorders, v.Version
	}

	if err = q.TouchNativeStockOwner(ctx, owner); err != nil {
		return StockState{}, err
	}
	current, err := q.ReadStockStateQuantities(ctx, owner)
	if err != nil {
		return StockState{}, err
	}
	old := StockState{ManageStock: managed, StockStatus: status}
	if managed && current.Balances > 0 {
		qty := int(current.Total)
		old.Quantity = &qty
	}
	next, err := transition(old)
	if err != nil {
		return StockState{}, err
	}
	if reflect.DeepEqual(next, old) {
		return old, nil
	}
	if variation != 0 && p.Managed && (!managed || !next.ManageStock) {
		return StockState{}, &adminerr.ConflictError{}
	}
	if next.ManageStock {
		if next.Quantity == nil || settledStockStatus(true, *next.Quantity, backorders, "") != next.StockStatus {
			return StockState{}, &adminerr.ConflictError{}
		}
	} else if variation == 0 && p.ProductKind == "variable" {
		if !managed {
			return StockState{}, catalogInvalid("Variable product stock status is derived from its variants.")
		}
		next.StockStatus, err = q.ReadFamilyStockStatus(ctx, id)
		if err != nil {
			return StockState{}, err
		}
	}
	if managed && !next.ManageStock {
		if current.Reserved > 0 {
			return StockState{}, &adminerr.ConflictError{}
		}
		err = q.ClearProductBalances(ctx, owner)
		if platformdb.Raised(err, "named stock belongs to an active checkout") {
			return StockState{}, &adminerr.Error{Status: 409, Code: "below_holds", Message: "An active checkout holds this stock. Try again after checkout finishes."}
		}
		if err != nil {
			return StockState{}, err
		}
	} else if next.ManageStock {
		qty := 0
		if next.Quantity != nil {
			qty = *next.Quantity
		}
		if err = q.InitializeUnassignedLocation(ctx); err != nil {
			return StockState{}, err
		}
		var loc int64
		if !managed && qty > 0 {
			loc, err = productLocation(ctx, q)
			if err != nil {
				return StockState{}, err
			}
		}
		if err = adjustBalance(ctx, q, owner, current.Total, qty, loc); err != nil {
			return StockState{}, err
		}
	}
	var n int64
	if variation == 0 {
		n, err = q.ChangeProductStockMode(ctx, sqlc.ChangeProductStockModeParams{ProductID: id, Managed: next.ManageStock, Status: next.StockStatus, Version: version})
	} else {
		n, err = q.ChangeVariantStockMode(ctx, sqlc.ChangeVariantStockModeParams{ProductID: id, VariantID: variation, Managed: next.ManageStock, Status: next.StockStatus, Version: version})
	}
	var conflict *pgconn.PgError
	if errors.As(err, &conflict) && conflict.Code == "23503" && conflict.Message == "stock has outstanding commitments" {
		return StockState{}, &adminerr.ConflictError{}
	}
	if err != nil {
		return StockState{}, err
	}
	if n != 1 {
		return StockState{}, &adminerr.ConflictError{}
	}
	return next, publishStock(ctx, tx, store, id, variation)
}

func publishStock(ctx context.Context, tx pgx.Tx, store uuid.UUID, product, variant int64) error {
	if variant != 0 {
		return platformevents.Publish(ctx, tx, "inventory.changed", product, variant)
	}
	return platformevents.Publish(ctx, tx, "inventory.changed", 0, product)
}

func requireInventoryWritable(ctx context.Context, q *sqlc.Queries, store uuid.UUID) error {
	locked, err := q.NativeInventoryLocked(ctx)
	if err != nil {
		return err
	}
	if locked {
		return &adminerr.Error{Status: 409, Code: "merqa_inventory_locked", Message: "Inventory updates are disabled in Settings."}
	}
	return nil
}

func patchCatalogStock(ctx context.Context, tx pgx.Tx, store uuid.UUID, id, variant int64, manage *bool, status *string) error {
	_, err := changeStockState(ctx, tx, store, id, variant, func(old StockState) (StockState, error) { return catalogStock(old, manage, status), nil })
	return err
}
