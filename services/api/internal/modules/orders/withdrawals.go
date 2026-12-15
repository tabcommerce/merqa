package orders

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type WithdrawalHandling struct {
	OrderID     int64  `json:"order_id,omitempty"`
	OrderNumber string `json:"order_number,omitempty"`
	ReceiptID   int64  `json:"receipt_id"`
	HandledBy   string `json:"handled_by" format:"uuid"`
	HandledAt   string `json:"handled_at" format:"date-time"`
}

type UnmatchedWithdrawal struct {
	OrderID     int64  `json:"order_id,omitempty"`
	OrderNumber string `json:"order_number,omitempty"`
	Withdrawal
	ReceiptID     int64  `json:"receipt_id"`
	HandledBy     string `json:"handled_by,omitempty" format:"uuid"`
	HandledByName string `json:"handled_by_name,omitempty" doc:"The handler's name while they are an owner or team member of this store"`
	HandledAt     string `json:"handled_at,omitempty" format:"date-time"`
}

type WithdrawalInbox struct {
	Available bool                  `json:"available"`
	Items     []UnmatchedWithdrawal `json:"items"`
	HasMore   bool                  `json:"has_more"`
}

type WithdrawalQuery struct {
	Status  string `json:"status"`
	Page    int    `json:"page"`
	PerPage int    `json:"per_page"`
}

func (s *Service) UnmatchedWithdrawals(ctx context.Context, _ uuid.UUID, in WithdrawalQuery) (WithdrawalInbox, error) {
	out := WithdrawalInbox{Available: true, Items: []UnmatchedWithdrawal{}}
	rows, err := sqlc.New(s.deps.DB).UnmatchedWithdrawals(ctx, sqlc.UnmatchedWithdrawalsParams{Handled: in.Status == "handled", PageSize: int32(in.PerPage + 1), PageOffset: int32((in.Page - 1) * in.PerPage)})
	if err != nil {
		return out, err
	}
	out.HasMore = len(rows) > in.PerPage
	for _, r := range rows[:min(len(rows), in.PerPage)] {
		item := UnmatchedWithdrawal{OrderID: r.LinkedOrderID, OrderNumber: r.OrderNumber, ReceiptID: r.ID, HandledBy: r.Handler, HandledByName: r.HandlerName}
		if err := json.Unmarshal(r.Statement, &item.Withdrawal); err != nil {
			return out, err
		}
		item.ReceivedAt = r.ReceivedAt.UTC().Format(time.RFC3339Nano)
		if r.HandledAt.Valid {
			item.HandledAt = r.HandledAt.Time.UTC().Format(time.RFC3339Nano)
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

func (s *Service) HandleWithdrawal(ctx context.Context, a audit.Actor, id, order int64) (WithdrawalHandling, error) {
	var result sqlc.HandleWithdrawalRow
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		result, err = q.HandleWithdrawal(ctx, sqlc.HandleWithdrawalParams{Actor: a.UserID, Receipt: id, OrderID: order})
		if err != nil || order == 0 {
			return err
		}
		_, err = systemNote(ctx, q, order, false, "Withdrawal statement received.", "withdrawal:"+ref(id), "withdrawal_received", nil)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = refuse(404, "withdrawal_not_found", "The statement or requested order was not found.")
	}
	s.audit(ctx, a, audit.Write{Action: "withdrawal.handle", ResourceType: "withdrawal", ResourceID: ref(id)}, err)
	if err != nil {
		return WithdrawalHandling{}, err
	}
	return WithdrawalHandling{OrderID: result.LinkedOrderID, OrderNumber: result.OrderNumber, ReceiptID: id, HandledBy: result.Handler, HandledAt: result.HandledAt.Time.UTC().Format(time.RFC3339Nano)}, nil
}
