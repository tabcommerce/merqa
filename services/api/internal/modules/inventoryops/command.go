package inventoryops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/db"
)

// NamedCommands applies stock commands to the store's own balances, the rows the products module writes
// and Storefront sells from.
type NamedCommands struct {
	DB *pgxpool.Pool
}

// NamedCommand changes an owner's balance at a named Location by Delta, provided the owner is still at
// Version and its total is still Expected. A count changes the owner total by Delta. With Allocate the
// units come from Unassigned (Delta > 0) or go back to it, and the total stays.
type NamedCommand struct {
	ID, Version                      uuid.UUID
	Owner, Location, Expected, Delta int64
	Allocate                         bool
}

var (
	errChanged  = errors.New("named stock command precondition changed")
	errLocation = &adminerr.Error{Status: 422, Code: "invalid_location", Message: "Choose an active location."}
	errShort    = &adminerr.Error{Status: 409, Code: "insufficient_stock", Message: "There is not enough stock there to move."}
	errHeld     = &adminerr.Error{Status: 409, Code: "below_holds", Message: "Open orders hold more stock at this location."}
)

// The digest of a count keeps its inputs; an allocation of the same units is another intent.
func (c NamedCommand) digest(store uuid.UUID) [32]byte {
	kind := "stock/v1"
	if c.Allocate {
		kind = "stock-allocation/v1"
	}
	return sha256.Sum256([]byte(fmt.Sprintf("%s\n%s\n%x\n%s\n%s\n%d\n%d\n%d\n%d", kind, store, nativesource.OriginKey(store), c.ID, c.Version, c.Owner, c.Location, c.Expected, c.Delta)))
}

// Execute applies the command, its ledger lines and its record in one transaction. A repeat of the same
// command changes nothing; the same id with another intent is refused. A total that moved since the
// caller read it is *adminerr.InventoryChangedError.
func (e NamedCommands) Execute(ctx context.Context, store uuid.UUID, c NamedCommand) error {
	return pgx.BeginFunc(ctx, e.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		found, err := lock(ctx, q, store, c.Owner)
		if err != nil {
			return err
		}
		return c.apply(ctx, tx, found)
	})
}

// apply runs in the transaction that holds found's locks.
func (c NamedCommand) apply(ctx context.Context, tx pgx.Tx, found CountReview) error {
	q := sqlc.New(tx)
	// A ledger line holds a 32-bit delta.
	if c.ID == uuid.Nil || c.Owner != found.Owner || c.Location <= 0 || c.Delta == 0 || c.Delta < math.MinInt32 || c.Delta > math.MaxInt32 {
		return errChanged
	}
	digest := c.digest(found.Store)
	applied, err := q.ReadNamedStockCommand(ctx, c.ID)
	if err == nil {
		if !bytes.Equal(applied, digest[:]) {
			return errChanged
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if found.Version != c.Version {
		return errChanged
	}
	if found.Quantity != c.Expected {
		return &adminerr.InventoryChangedError{Current: int(found.Quantity)}
	}
	if _, open := found.Balances[c.Location]; !open {
		n, err := q.OpenNamedStockBalance(ctx, sqlc.OpenNamedStockBalanceParams{OwnerID: c.Owner, LocationID: c.Location})
		if err != nil {
			return err
		}
		if n != 1 {
			return errLocation
		}
	}
	locations, deltas, total, reason := []int64{c.Location}, []int64{c.Delta}, found.Quantity+c.Delta, "count"
	if c.Allocate {
		locations, deltas, total, reason = []int64{0, c.Location}, []int64{-c.Delta, c.Delta}, found.Quantity, "allocation"
	}
	holds, err := q.NamedOwnerHolds(ctx, c.Owner)
	if err != nil {
		return err
	}
	held := map[int64]int64{}
	for _, h := range holds {
		held[h.LocationID] = h.Quantity
	}
	befores, afters := make([]int64, len(locations)), make([]int64, len(locations))
	for i, location := range locations {
		befores[i] = found.Balances[location]
		afters[i] = befores[i] + deltas[i]
		if deltas[i] > 0 {
			continue
		}
		if afters[i] < 0 {
			return errShort
		}
		if afters[i] < held[location] {
			return errHeld
		}
	}
	if err := q.InsertNamedStockCommand(ctx, sqlc.InsertNamedStockCommandParams{CommandID: c.ID, OwnerID: c.Owner, LocationID: c.Location, ExpectedVersion: c.Version, ExpectedStock: c.Expected, Delta: c.Delta, Digest: digest[:]}); err != nil {
		return err
	}
	n, err := q.SetNamedStockBalances(ctx, sqlc.SetNamedStockBalancesParams{OwnerID: c.Owner, Locations: locations, Quantities: afters})
	// The balance trigger keeps the floor of a checkout attempt's hold.
	if platformdb.Raised(err, "named stock belongs to an active checkout") {
		return errHeld
	}
	if err != nil {
		return err
	}
	if n != int64(len(locations)) {
		return errChanged
	}
	if err := q.TouchNamedStockOwner(ctx, c.Owner); err != nil {
		return err
	}
	if err := platformevents.Publish(ctx, tx, "inventory.changed", 0, c.Owner); err != nil {
		return err
	}
	return q.RecordNamedStockMovements(ctx, sqlc.RecordNamedStockMovementsParams{OwnerID: c.Owner, OwnerTotal: total, Reason: reason, RequestID: c.ID.String(), Locations: locations, Befores: befores, Deltas: deltas})
}
