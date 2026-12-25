package inventoryops

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var errInvalidDocument = &adminerr.Error{Status: 422, Code: "invalid_inventory_request", Message: "Check the document, locations, items and quantities."}

func documentKind(kind string) string {
	if kind == "purchase" {
		return "purchase_order"
	}
	return kind
}

const documentPageSize = 50

func readDocuments(ctx context.Context, q *sqlc.Queries, filter sqlc.ReadStockDocumentsParams) (Documents, error) {
	out := Documents{Items: []StockDocument{}}
	locked, err := q.NativeInventoryLocked(ctx)
	if err != nil {
		return out, err
	}
	out.ReadOnly = locked
	filter.PageSize = documentPageSize + 1
	rows, err := q.ReadStockDocuments(ctx, filter)
	if err != nil {
		return out, err
	}
	if len(rows) > documentPageSize {
		rows = rows[:documentPageSize]
		out.NextBefore = rows[len(rows)-1].ID
	}
	for _, r := range rows {
		d := StockDocument{
			ID: r.ID, Kind: r.Kind, State: r.State, Version: r.Version, ReadOnly: locked,
			SourceID: r.SourceID, DestinationID: r.DestinationID,
			Supplier: r.Supplier, Reference: r.Reference, ExpectedDate: r.ExpectedDate,
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		}
		if err := json.Unmarshal(r.Lines, &d.Lines); err != nil {
			return out, err
		}
		out.Items = append(out.Items, d)
	}
	return out, nil
}

func readDocument(ctx context.Context, q *sqlc.Queries, id int64) (StockDocument, error) {
	page, err := readDocuments(ctx, q, sqlc.ReadStockDocumentsParams{DocumentID: id})
	if err != nil {
		return StockDocument{}, err
	}
	if len(page.Items) == 0 {
		return StockDocument{}, errNoReceipt
	}
	return page.Items[0], nil
}

// The receipt serializes retries. The same location lock as location.save protects
// the active endpoints and document state until all stock changes commit.
func (s *Service) documentRequest(ctx context.Context, store uuid.UUID, phase, action string, target int64, key string, input *Mutation) (out Receipt, err error) {
	id, err := uuid.Parse(key)
	if err != nil || id == uuid.Nil || target < 0 || (action == "document.create") != (target == 0) || (phase != "prepare" && phase != "apply") {
		return out, errInvalidDocument
	}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if phase == "prepare" {
			if _, err := q.PrepareInventoryReceipt(ctx, sqlc.PrepareInventoryReceiptParams{RequestID: id, Action: action, TargetID: target}); err != nil {
				return err
			}
		}
		r, digest, err := lockReceipt(ctx, q, store, id, action, target)
		if err != nil {
			return err
		}
		out = r
		if r.State == "expired" || (phase == "prepare" && r.State == "applied") {
			return nil
		}
		var intent []byte
		var m Mutation
		if phase == "apply" {
			if input == nil {
				return errInvalidDocument
			}
			m = *input
			m.Lines = slices.Clone(m.Lines)
			slices.SortFunc(m.Lines, func(a, b StockMutationLine) int { return cmp.Compare(a.ProductID, b.ProductID) })
			intent = []byte(inventoryDigest(m))
			if r.State == "applied" {
				if !bytes.Equal(digest, intent) {
					return &adminerr.ConflictError{}
				}
				return nil
			}
		}
		if r.State != "prepared" {
			return &adminerr.ConflictError{}
		}
		// Take locks in the same order as a catalog inventory adjustment.
		if phase == "apply" {
			if err := q.LockNativeCatalogWrites(ctx); err != nil {
				return err
			}
		}
		if err := q.LockInventoryLocations(ctx); err != nil {
			return err
		}
		locs, err := readLocations(ctx, q)
		if err != nil {
			return err
		}
		if locs.ReadOnly {
			return &adminerr.Error{Status: 409, Code: "merqa_inventory_locked", Message: "Inventory is read-only."}
		}
		if phase == "prepare" {
			return nil
		}
		resource := target
		if target == 0 {
			resource, err = createDocument(ctx, q, locs, m)
		} else {
			err = transitionDocument(ctx, tx, store, locs, target, m)
		}
		if err != nil {
			return err
		}
		if err := q.ApplyInventoryReceipt(ctx, sqlc.ApplyInventoryReceiptParams{RequestID: id, IntentDigest: intent, ResourceID: resource}); err != nil {
			return err
		}
		out.ResourceID, out.State = resource, "applied"
		return nil
	})
	if err != nil {
		return Receipt{}, err
	}
	return out, nil
}

func activeLocation(locs Locations, id int64) bool {
	for _, l := range locs.Items {
		if l.ID == id && l.Active {
			return true
		}
	}
	return false
}

// Lines have already been sorted by owner, the stock lock order.
func validDocumentLines(lines []StockMutationLine) bool {
	if len(lines) == 0 || len(lines) > 50 {
		return false
	}
	var prev int64
	for _, l := range lines {
		if l.ProductID <= prev || l.Quantity < 1 || l.Quantity > 1000000 {
			return false
		}
		prev = l.ProductID
	}
	return true
}

func createDocument(ctx context.Context, q *sqlc.Queries, locs Locations, m Mutation) (int64, error) {
	m.Supplier = strings.TrimSpace(m.Supplier)
	m.Reference = strings.TrimSpace(m.Reference)
	if !validDocumentLines(m.Lines) || m.Transition != "" || m.ConfirmReturn || m.ExpectedVersion != "" {
		return 0, errInvalidDocument
	}
	switch m.Kind {
	case "purchase":
		if m.Supplier == "" || m.SourceID != 0 {
			return 0, errInvalidDocument
		}
	case "transfer":
		if m.Supplier != "" || m.SourceID == m.DestinationID || !activeLocation(locs, m.SourceID) {
			return 0, errInvalidDocument
		}
	default:
		return 0, errInvalidDocument
	}
	if !activeLocation(locs, m.DestinationID) {
		return 0, errLocation
	}
	if m.ExpectedDate != "" {
		if day, err := time.Parse(time.DateOnly, m.ExpectedDate); err != nil || day.Year() < 1 {
			return 0, errInvalidDocument
		}
	}
	id, err := q.CreateStockDocument(ctx, sqlc.CreateStockDocumentParams{
		Kind: documentKind(m.Kind), SourceID: m.SourceID, DestinationID: m.DestinationID,
		Supplier: m.Supplier, Reference: m.Reference, ExpectedDate: m.ExpectedDate,
	})
	if err != nil {
		return 0, err
	}
	batch := sqlc.CreateStockDocumentLinesParams{DocumentID: id}
	for _, line := range m.Lines {
		batch.Owners = append(batch.Owners, line.ProductID)
		batch.Quantities = append(batch.Quantities, int32(line.Quantity))
	}
	owners, err := lockDocumentOwners(ctx, q, batch.Owners)
	if err != nil {
		return 0, err
	}
	if len(owners) != len(m.Lines) {
		return 0, errInvalidDocument
	}
	// The input and the locked snapshots are both ordered by owner.
	for _, owner := range owners {
		batch.Titles = append(batch.Titles, owner.Title)
		batch.Skus = append(batch.Skus, owner.Sku)
	}
	n, err := q.CreateStockDocumentLines(ctx, batch)
	if err != nil {
		return 0, err
	}
	if n != int64(len(m.Lines)) {
		return 0, &adminerr.ConflictError{}
	}
	return id, nil
}

// Tracked items created without an initial count may have no ledger yet.
// Opening the ledger must leave any existing stock version intact.
func lockDocumentOwners(ctx context.Context, q *sqlc.Queries, ids []int64) ([]sqlc.LockStockDocumentOwnersRow, error) {
	if err := q.EnsureStockDocumentOwners(ctx, ids); err != nil {
		return nil, err
	}
	return q.LockStockDocumentOwners(ctx, ids)
}
