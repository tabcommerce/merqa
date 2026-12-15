package products

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/inventoryops"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// SetInventoryWithReceipt changes the owner's total through Unassigned. The receipt,
// stock adjustment and collection changes commit together. The same intent can be replayed.
func (s *Service) SetInventoryWithReceipt(ctx context.Context, actor audit.Actor, product, variation int64, expected, quantity int, request uuid.UUID) (inventoryops.Receipt, error) {
	var out inventoryops.Receipt
	if request == uuid.Nil || quantity < -1000000 || quantity > 1000000 {
		return out, catalogInvalid("Invalid stock adjustment.")
	}
	owner := product
	if variation != 0 {
		owner = variation
	}
	const action = "stock.set_total"
	intent := sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%d/%d", actor.IntegrationID, product, variation, quantity)))
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		_, err := q.PrepareInventoryReceipt(ctx, sqlc.PrepareInventoryReceiptParams{RequestID: request, Action: action, TargetID: owner})
		if err != nil {
			return err
		}
		row, err := q.LockInventoryReceipt(ctx, request)
		if err != nil {
			return err
		}
		out = inventoryops.Receipt{RequestID: request.String(), Action: action, TargetID: owner, State: "applied", Deadline: row.Deadline, ResourceID: owner}
		if row.Action != action || row.TargetID != owner {
			return &adminerr.ConflictError{}
		}
		if row.Status == "applied" && bytes.Equal(row.IntentDigest, intent[:]) {
			return nil
		}
		if row.Status != "prepared" || row.PastDeadline {
			return &adminerr.ConflictError{}
		}
		_, restated, err := adjustInventory(ctx, tx, actor.StoreID, product, variation, expected, quantity, 0)
		if err != nil {
			return err
		}
		if restated {
			if err = content.RecomputeProductMemberships(ctx, tx, actor.StoreID, product); err != nil {
				return err
			}
		}
		return q.ApplyInventoryReceipt(ctx, sqlc.ApplyInventoryReceiptParams{RequestID: request, IntentDigest: intent[:], ResourceID: owner})
	})
	s.deps.Audit.Record(ctx, actor, audit.Write{Action: "inventory.set", ResourceType: "product", ResourceID: fmt.Sprint(product), Request: map[string]any{"request_id": request, "quantity": quantity}}, err)
	if err != nil {
		return inventoryops.Receipt{}, err
	}
	return out, nil
}
