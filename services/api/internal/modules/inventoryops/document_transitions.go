package inventoryops

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/db"
)

type documentMovement struct {
	owner, location int64
	delta           int
	reason          string
}

// Plan the complete change against the reviewed document before touching stock.
// A completed line may refer to a deleted product. Only lock owners that move.
func (d StockDocument) plan(m Mutation) (string, []documentMovement, error) {
	purchase := d.Kind == "purchase"
	open := d.State == "partially_received" || purchase && d.State == "ordered" || !purchase && d.State == "in_transit"
	if len(d.Lines) == 0 || len(d.Lines) > 50 || m.ConfirmReturn != (m.Transition == "return") || m.Transition != "receive" && len(m.Lines) > 0 {
		return "", nil, errInvalidDocument
	}
	for _, line := range d.Lines {
		if line.Quantity <= 0 || line.Received < 0 || line.Received > line.Quantity || (d.State == "draft" && line.Received != 0) {
			return "", nil, errInvalidDocument
		}
	}
	switch m.Transition {
	case "order":
		if purchase && d.State == "draft" {
			return "ordered", nil, nil
		}
	case "cancel":
		if d.State == "draft" || purchase && open {
			return "cancelled", nil, nil
		}
	case "dispatch", "return":
		dispatch := m.Transition == "dispatch"
		if purchase || dispatch && d.State != "draft" || !dispatch && !open {
			return "", nil, errInvalidDocument
		}
		var moves []documentMovement
		for _, l := range d.Lines {
			if dispatch {
				moves = append(moves, documentMovement{l.ProductID, d.SourceID, -l.Quantity, "dispatch"})
			} else if remaining := l.Quantity - l.Received; remaining > 0 {
				moves = append(moves, documentMovement{l.ProductID, d.SourceID, remaining, "transfer_return"})
			}
		}
		if dispatch {
			return "in_transit", moves, nil
		}
		return "returned", moves, nil
	case "receive":
		if !open || !validDocumentLines(m.Lines) {
			return "", nil, errInvalidDocument
		}
		picked := make(map[int64]int, len(m.Lines))
		for _, l := range m.Lines {
			picked[l.ProductID] = l.Quantity
		}
		state := "received"
		var moves []documentMovement
		for _, l := range d.Lines {
			n := picked[l.ProductID]
			if n > l.Quantity-l.Received {
				return "", nil, errInvalidDocument
			}
			if n < l.Quantity-l.Received {
				state = "partially_received"
			}
			if n > 0 {
				moves = append(moves, documentMovement{l.ProductID, d.DestinationID, n, d.Kind + "_receipt"})
			}
		}
		if len(moves) != len(picked) {
			return "", nil, errInvalidDocument
		}
		return state, moves, nil
	}
	return "", nil, errInvalidDocument
}

func transitionDocument(ctx context.Context, tx pgx.Tx, store uuid.UUID, locs Locations, id int64, m Mutation) error {
	q := sqlc.New(tx)
	d, err := readDocument(ctx, q, id)
	if err != nil {
		return err
	}
	if m.ExpectedVersion != d.Version {
		return &adminerr.ConflictError{}
	}
	state, moves, err := d.plan(m)
	if err != nil {
		return err
	}
	if state != "cancelled" && (!activeLocation(locs, d.DestinationID) || d.Kind == "transfer" && !activeLocation(locs, d.SourceID)) {
		return errLocation
	}
	n, err := q.AdvanceStockDocument(ctx, sqlc.AdvanceStockDocumentParams{DocumentID: id, State: state, ExpectedVersion: d.Version})
	if err != nil {
		return err
	}
	if n != 1 {
		return &adminerr.ConflictError{}
	}
	if len(moves) == 0 {
		return nil
	}
	return applyDocumentMoves(ctx, tx, store, id, moves)
}

type stockPosting struct {
	Owner   int64     `json:"owner_id"`
	Delta   int       `json:"delta"`
	Total   int64     `json:"total"`
	Command uuid.UUID `json:"command_id"`
	Version uuid.UUID `json:"version"`
	Digest  string    `json:"digest"`
}

// Posting one document changes a single location. Lock the affected owners
// then all of their balances in numerical order, as in a checkout.
func applyDocumentMoves(ctx context.Context, tx pgx.Tx, store uuid.UUID, id int64, moves []documentMovement) error {
	q := sqlc.New(tx)
	location, reason := moves[0].location, moves[0].reason
	ids := make([]int64, len(moves))
	for i, m := range moves {
		ids[i] = m.owner
	}
	owners, err := lockDocumentOwners(ctx, q, ids)
	if err != nil {
		return err
	}
	if len(owners) != len(ids) {
		return &adminerr.ConflictError{}
	}
	if err := q.OpenStockDocumentBalances(ctx, sqlc.OpenStockDocumentBalancesParams{Ids: ids, LocationID: location}); err != nil {
		return err
	}
	balances, err := q.LockStockDocumentBalances(ctx, ids)
	if err != nil {
		return err
	}
	totals, at, held := map[int64]int64{}, map[int64]int64{}, map[int64]int64{}
	for _, b := range balances {
		totals[b.OwnerID] += b.Quantity
		if b.LocationID == location {
			at[b.OwnerID] = b.Quantity
		}
	}
	if reason == "dispatch" {
		holds, err := q.StockDocumentHolds(ctx, sqlc.StockDocumentHoldsParams{Ids: ids, LocationID: location})
		if err != nil {
			return err
		}
		for _, h := range holds {
			held[h.OwnerID.Int64] = h.Quantity
		}
	}
	postings := make([]stockPosting, len(moves))
	statuses := make([]string, len(moves))
	for i, m := range moves {
		if owners[i].OwnerID != m.owner {
			return &adminerr.ConflictError{}
		}
		after := at[m.owner] + int64(m.delta)
		if after < 0 {
			return errShort
		}
		if m.delta < 0 && after < held[m.owner] {
			return errHeld
		}
		total := totals[m.owner] + int64(m.delta)
		if at[m.owner] > math.MaxInt32 || after > math.MaxInt32 || total > math.MaxInt32 || total < math.MinInt32 {
			return errInvalidDocument
		}
		statuses[i] = TrackedStockStatus(int(total), owners[i].Backorders)
		c := NamedCommand{ID: uuid.New(), Owner: m.owner, Location: location, Version: owners[i].Version, Expected: totals[m.owner], Delta: int64(m.delta)}
		digest := c.digest(store)
		postings[i] = stockPosting{Owner: m.owner, Delta: m.delta, Total: c.Expected, Command: c.ID, Version: c.Version, Digest: hex.EncodeToString(digest[:])}
	}
	data, err := json.Marshal(postings)
	if err != nil {
		return err
	}
	n, err := q.ApplyStockDocumentMoves(ctx, sqlc.ApplyStockDocumentMovesParams{DocumentID: id, LocationID: location, Reason: reason, Moves: data})
	if platformdb.Raised(err, "named stock belongs to an active checkout") {
		return errHeld
	}
	if err != nil {
		return err
	}
	if n != int64(len(moves)) {
		return &adminerr.ConflictError{}
	}
	changed, err := q.RefreshStockDocumentCatalog(ctx, sqlc.RefreshStockDocumentCatalogParams{Ids: ids, Statuses: statuses})
	if err != nil {
		return err
	}
	if err := content.RecomputeProductMemberships(ctx, tx, store, changed...); err != nil {
		return err
	}
	return platformevents.Publish(ctx, tx, "inventory.changed", 0, ids...)
}
