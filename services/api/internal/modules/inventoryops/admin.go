package inventoryops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// The stock actions a request can prepare and apply.
const (
	actionCount    = "stock.count"
	actionAllocate = "stock.allocate"
)

var errNoReceipt = &adminerr.Error{Status: 404, Code: "not_found", Message: "No such inventory document or receipt."}

func (s *Service) locations(ctx context.Context, store uuid.UUID) (Locations, error) {
	return readLocations(ctx, sqlc.New(s.deps.DB))
}

func readLocations(ctx context.Context, q *sqlc.Queries) (Locations, error) {
	out := Locations{Items: []StockLocation{}}
	locked, err := q.NativeInventoryLocked(ctx)
	if err != nil {
		return out, err
	}
	out.ReadOnly = locked
	rows, err := q.AdminInventoryLocations(ctx)
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		var address locationAddress
		if err := json.Unmarshal(row.AddressFields, &address); err != nil {
			return out, err
		}
		l := StockLocation{IsDefault: row.LocationID == 1, ID: row.LocationID, Name: row.Name, Active: row.Active, CountryCode: row.CountryCode, FulfillsOnline: row.FulfillsOnline, PickupEnabled: row.PickupEnabled, Rank: int(row.Rank), State: address.State, City: address.City, Postcode: address.Postcode, Address: address.Address, Phone: address.Phone}
		l.Version = inventoryDigest(l)
		out.Items = append(out.Items, l)
	}
	out.Version = inventoryDigest(out.Items)
	return out, nil
}

func inventoryDigest(value any) string {
	raw, _ := json.Marshal(value)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func inventoryError(err error) error {
	if errors.Is(err, errChanged) || errors.Is(err, pgx.ErrNoRows) {
		return &adminerr.ConflictError{}
	}
	return err
}

// stockOwner answers the product or variant behind a stock owner id.
func stockOwner(ctx context.Context, q *sqlc.Queries, store uuid.UUID, id int64) (sqlc.InventoryStockOwnerRow, error) {
	row, err := q.InventoryStockOwner(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, &adminerr.Error{Status: 404, Code: "not_found", Message: "Stock owner unavailable."}
	}
	return row, err
}

func (s *Service) stock(ctx context.Context, store uuid.UUID, id int64) (Stock, error) {
	q := sqlc.New(s.deps.DB)
	item, err := stockOwner(ctx, q, store, id)
	if err != nil {
		return Stock{}, err
	}
	review, err := NamedCommands{DB: s.deps.DB}.Observe(ctx, store, id)
	if err != nil {
		return Stock{}, err
	}
	locs, err := s.locations(ctx, store)
	if err != nil {
		return Stock{}, err
	}
	moves, err := q.AdminInventoryMovements(ctx, id)
	if err != nil {
		return Stock{}, err
	}
	out := Stock{ProductID: id, Name: item.Name, SKU: item.Sku, Version: reviewVersion(review), Quantity: int(review.Quantity), ReadOnly: item.Locked || !item.Managed || review.Version == uuid.Nil, Movements: []StockMovement{}, Balances: []StockLocationBalance{{Name: "Unassigned", Quantity: int(review.Balances[0])}}}
	for _, l := range locs.Items {
		if n, ok := review.Balances[l.ID]; ok {
			out.Balances = append(out.Balances, StockLocationBalance{LocationID: l.ID, Name: l.Name, Quantity: int(n)})
		}
	}
	for _, m := range moves {
		out.Movements = append(out.Movements, StockMovement{ID: m.ID, ProductID: id, LocationID: m.LocationID, Delta: int(m.Delta), Before: int(m.BeforeBalance), After: int(m.AfterBalance), NativeTotal: int(m.OwnerTotal), Kind: m.Kind, ReferenceID: m.ReferenceID, RequestID: m.RequestID, CreatedAt: m.CreatedAt})
	}
	return out, nil
}

// lockReceipt reads a request's receipt under its row lock; action is "" when any action may own it.
func lockReceipt(ctx context.Context, q *sqlc.Queries, store, id uuid.UUID, action string, target int64) (Receipt, []byte, error) {
	row, err := q.LockInventoryReceipt(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Receipt{}, nil, errNoReceipt
	}
	if err != nil {
		return Receipt{}, nil, err
	}
	if action != "" && (row.Retired || row.Action != action || row.TargetID != target) {
		return Receipt{}, nil, &adminerr.Error{Status: 409, Code: "merqa_conflict", Message: "This request was prepared for another inventory operation."}
	}
	out := Receipt{RequestID: id.String(), Action: row.Action, TargetID: row.TargetID, State: row.Status, Deadline: row.Deadline, ResourceID: row.ResourceID}
	if out.State == "prepared" && row.PastDeadline {
		out.State = "expired"
	}
	return out, row.IntentDigest, nil
}

func (s *Service) receipt(ctx context.Context, store uuid.UUID, key string) (Receipt, error) {
	id, err := uuid.Parse(key)
	if err != nil {
		return Receipt{}, errNoReceipt
	}
	out, _, err := lockReceipt(ctx, sqlc.New(s.deps.DB), store, id, "", 0)
	return out, err
}

// writable refuses a stock write on an owner that tracks no stock or while the store locks inventory.
func writable(ctx context.Context, q *sqlc.Queries, store uuid.UUID, id int64) error {
	item, err := stockOwner(ctx, q, store, id)
	if err != nil {
		return err
	}
	if item.Locked {
		return &adminerr.Error{Status: 409, Code: "merqa_inventory_locked", Message: "Inventory is read-only."}
	}
	if !item.Managed {
		return &adminerr.Error{Status: 409, Code: "merqa_v2_stock_disabled", Message: "The item does not manage its own stock."}
	}
	return nil
}

// check validates the body of an apply.
func (m *Mutation) check(action string) error {
	if m == nil || m.LocationID <= 0 || m.Quantity == nil || *m.Quantity < 0 || *m.Quantity > 1000000 {
		return &adminerr.Error{Status: 422, Code: "invalid_count", Message: "Choose a named location and an absolute quantity."}
	}
	if action == actionAllocate && (*m.Quantity == 0 || m.Direction != "assign" && m.Direction != "unassign") {
		return &adminerr.Error{Status: 422, Code: "invalid_allocation", Message: "Choose a direction and a quantity to move."}
	}
	return nil
}

// command is the stock command a checked body asks for, against the stock found under the owner's locks:
// a count sets the location to the quantity, an allocation moves the quantity from or to Unassigned.
func (m *Mutation) command(action string, id uuid.UUID, found CountReview) NamedCommand {
	c := NamedCommand{ID: id, Version: found.Version, Owner: found.Owner, Location: m.LocationID, Expected: found.Quantity, Delta: int64(*m.Quantity) - found.Balances[m.LocationID]}
	if action == actionAllocate {
		c.Allocate, c.Delta = true, int64(*m.Quantity)
		if m.Direction == "unassign" {
			c.Delta = -c.Delta
		}
	}
	return c
}

// intent identifies what an apply asks for, so that a repeat is told from a changed request.
func (m *Mutation) intent(action string, target int64) []byte {
	raw, _ := json.Marshal(struct {
		Action    string
		Target    int64
		Version   string
		Location  int64
		Quantity  int
		Direction string
		Reason    string
	}{action, target, m.ExpectedVersion, m.LocationID, *m.Quantity, m.Direction, m.Reason})
	sum := sha256.Sum256(raw)
	return sum[:]
}

// prepare opens a request for one action on one owner, once: a repeat answers the receipt as it is now.
func prepare(ctx context.Context, q *sqlc.Queries, store, id uuid.UUID, action string, target int64) (Receipt, error) {
	if err := q.EnsureStockDocumentOwners(ctx, []int64{target}); err != nil {
		return Receipt{}, err
	}
	created, err := q.PrepareInventoryReceipt(ctx, sqlc.PrepareInventoryReceiptParams{RequestID: id, Action: action, TargetID: target})
	if err != nil {
		return Receipt{}, err
	}
	if created == 1 {
		if err := writable(ctx, q, store, target); err != nil {
			return Receipt{}, err
		}
	}
	out, _, err := lockReceipt(ctx, q, store, id, action, target)
	return out, err
}

// apply writes the balances, the ledger, the command and the receipt in the caller's transaction. An
// applied request answers its receipt and writes nothing; an expired one is never applied.
func (m *Mutation) apply(ctx context.Context, tx pgx.Tx, store, id uuid.UUID, action string, target int64) (Receipt, error) {
	q := sqlc.New(tx)
	out, applied, err := lockReceipt(ctx, q, store, id, action, target)
	if err != nil || out.State == "expired" {
		return out, err
	}
	intent := m.intent(action, target)
	if out.State == "applied" {
		if !bytes.Equal(applied, intent) {
			return Receipt{}, &adminerr.ConflictError{}
		}
		return out, nil
	}
	if err := writable(ctx, q, store, target); err != nil {
		return Receipt{}, err
	}
	found, err := lock(ctx, q, store, target)
	if err != nil {
		return Receipt{}, inventoryError(err)
	}
	if m.ExpectedVersion != reviewVersion(found) {
		return Receipt{}, &adminerr.ConflictError{}
	}
	cmd := m.command(action, id, found)
	if cmd.Delta == 0 {
		return Receipt{}, &adminerr.Error{Status: 422, Code: "unchanged_count", Message: "The count already matches this location."}
	}
	if err := cmd.apply(ctx, tx, found); err != nil {
		return Receipt{}, inventoryError(err)
	}
	if err := q.ApplyInventoryReceipt(ctx, sqlc.ApplyInventoryReceiptParams{RequestID: id, IntentDigest: intent, ResourceID: target}); err != nil {
		return Receipt{}, err
	}
	out.State, out.ResourceID = "applied", target
	return out, nil
}

// request prepares or applies a stock request in one transaction.
func (s *Service) request(ctx context.Context, store uuid.UUID, phase, action string, target int64, key string, input *Mutation) (Receipt, error) {
	id, err := uuid.Parse(key)
	if err != nil || id == uuid.Nil || target < 1 {
		return Receipt{}, &adminerr.Error{Status: 422, Code: "invalid_count", Message: "Invalid stock count identity."}
	}
	if phase != "prepare" {
		if err := input.check(action); err != nil {
			return Receipt{}, err
		}
	}
	var out Receipt
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) (err error) {
		if phase == "prepare" {
			out, err = prepare(ctx, sqlc.New(tx), store, id, action, target)
		} else {
			out, err = input.apply(ctx, tx, store, id, action, target)
		}
		return err
	})
	if err != nil {
		return Receipt{}, err
	}
	return out, nil
}

func assignResult(out, data any, err error) error {
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, out)
}
