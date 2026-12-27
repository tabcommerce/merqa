package orders

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// PendingRestockLine identifies the original warehouse and outstanding units.
// The quantity, owner and location come from the confirmed refund projection.
type PendingRestockLine struct {
	LineID        int64 `json:"line_id"`
	OwnerID       int64 `json:"owner_id"`
	LocationID    int64 `json:"location_id"`
	Quantity      int32 `json:"quantity"`
	BalanceExists bool  `json:"balance_exists"`
}

type RestockResolution struct {
	Key             string `json:"key" format:"uuid" doc:"A new idempotency key for this decision"`
	CommandID       string `json:"command_id" format:"uuid" doc:"The pending refund.restock command key"`
	ExpectedVersion string `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
	Decision        string `json:"decision" enum:"post,write_off"`
	Reason          string `json:"reason" minLength:"1" maxLength:"1000"`
}

func pendingRestockLines(ctx context.Context, q *sqlc.Queries, id int64, command uuid.UUID) ([]PendingRestockLine, error) {
	rows, err := q.AdminPendingRestock(ctx, sqlc.AdminPendingRestockParams{OrderID: id, CommandID: command})
	if err != nil {
		return nil, err
	}
	lines := make([]PendingRestockLine, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, PendingRestockLine{LineID: row.LineID, OwnerID: row.OwnerID, LocationID: row.LocationID, Quantity: row.Quantity, BalanceExists: row.BalanceExists})
	}
	return lines, nil
}

// ResolveRefundRestock serializes a staff decision with the automatic stock
// worker. Neither path resubmits a payment or credits a substitute location.
func (s *Service) ResolveRefundRestock(ctx context.Context, actor audit.Actor, id int64, in RestockResolution) (OperationOutcome, error) {
	cmd, err := uuid.Parse(in.CommandID)
	if err != nil || cmd == uuid.Nil || id < 1 || !operationVersion.MatchString(in.ExpectedVersion) || (in.Decision != "post" && in.Decision != "write_off") ||
		strings.TrimSpace(in.Reason) == "" || utf8.RuneCountInString(in.Reason) > 1000 {
		return OperationOutcome{}, ErrOperationInvalid
	}
	if key, err := uuid.Parse(in.Key); err != nil || key == uuid.Nil || key == cmd {
		return OperationOutcome{}, ErrOperationInvalid
	}
	key, want := commandKey(operation, id, in.Key), digest(in)
	out := OperationOutcome{ID: id, Key: in.Key, Status: "saved"}
	err = s.lockedTx(ctx, actor.StoreID, id, func(tx pgx.Tx, q *sqlc.Queries, o *record) error {
		previous, found, err := replayed(ctx, q, actor.StoreID, key, operation, want)
		if err != nil {
			return err
		}
		if found {
			var first struct {
				Outcome OperationOutcome `json:"outcome"`
			}
			if err = json.Unmarshal(previous.Response, &first); err != nil {
				return err
			}
			out = first.Outcome
			return nil
		}
		if o.token() != in.ExpectedVersion {
			return errStale()
		}
		changed := refuse(409, "stock_unavailable", "The pending stock adjustment changed. Reload the order and check the original balances.")
		if o.RestockPending != cmd.String() {
			return changed
		}
		if err := lockInventoryForWrite(ctx, q); err != nil {
			return err
		}
		valid, err := q.AdminValidRestockSources(ctx, id)
		if err != nil {
			return err
		}
		if !valid {
			return refuse(409, "stock_unavailable", "Review the original refund and warehouse credits before resolving stock.")
		}
		lines, err := pendingRestockLines(ctx, q, id, cmd)
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			return changed
		}
		post := in.Decision == "post"
		var balances []units
		ownersByLine := map[int64]int64{}
		for _, l := range lines {
			if owner, ok := ownersByLine[l.LineID]; ok && owner != l.OwnerID {
				return changed
			}
			ownersByLine[l.LineID] = l.OwnerID
			if post {
				if !l.BalanceExists {
					return changed
				}
				balances = add(balances, l.OwnerID, l.LocationID, int64(l.Quantity))
			}
		}
		summary := "Refund stock written off"
		if post {
			if err = postRestock(ctx, tx, q, o, "order_refunded", balances); err != nil {
				return err
			}
			summary = "Refund stock posted"
		}
		counts, err := q.AdminResolvePendingRestock(ctx, sqlc.AdminResolvePendingRestockParams{OrderID: id, CommandID: cmd, Post: post})
		if err != nil {
			return err
		}
		if counts.RowsConsumed != int64(len(lines)) || counts.LinesReleased != int64(len(ownersByLine)) || counts.RefundsResolved != 1 {
			return changed
		}
		if _, err = q.AdminTouchOrder(ctx, sqlc.AdminTouchOrderParams{ID: id, At: stamp(s.now())}); err != nil {
			return err
		}
		if _, err = note(ctx, q, actor.StoreID, id, "staff", "", false, summary+" ("+cmd.String()+"). "+strings.TrimSpace(in.Reason), "refund-restock:"+cmd.String()); err != nil {
			return err
		}
		return receipt(ctx, q, actor.StoreID, id, key, operation, want, out.Status, map[string]any{
			"action": "refund-restock", "outcome": out, "actor_id": actor.UserID, "command_id": cmd, "decision": in.Decision, "reason": in.Reason, "lines": lines,
		})
	})
	s.audit(ctx, actor, audit.Write{Action: "order.resolve_refund_restock", ResourceType: "order", ResourceID: ref(id), Request: in}, err)
	if err != nil {
		return OperationOutcome{}, err
	}
	return out, nil
}
