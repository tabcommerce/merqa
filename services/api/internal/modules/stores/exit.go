package stores

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var ErrExitBlocked = errors.New("The platform service account is not ready to disconnect. Finish or cancel any open checkout and subscription in Billing, then retry when billing is available.")
var ErrExitAcknowledgement = errors.New("confirm that your public DNS and native WordPress checkout work independently before disconnecting")

// ErrInPlaceDomainConnected: an in-place domain still routes the merchant's hostname through the platform.
// Completing the exit clears the connection its pin relies on, so the rollback comes first.
var ErrInPlaceDomainConnected = errors.New("Finish the in-place domain rollback in Domains (restore its DNS and confirm it) before disconnecting")

type ExitGuard func(context.Context, uuid.UUID, func(pgx.Tx) error) error
type ExitState struct {
	Phase     string `json:"phase" enum:"connected,pending,disconnected"`
	LastError string `json:"last_error"`
}

func (s *Service) Exit(ctx context.Context, id uuid.UUID) (ExitState, error) {
	row, err := sqlc.New(s.deps.DB).GetStoreExit(ctx)
	if err != nil {
		return ExitState{}, err
	}
	return ExitState{row.Phase, row.LastError}, nil
}
func (s *Service) RequestExit(ctx context.Context, actor audit.Actor, ack bool) (ExitState, error) {
	id := actor.StoreID
	if !ack {
		return ExitState{}, ErrExitAcknowledgement
	}
	current, err := s.Exit(ctx, id)
	if err != nil {
		return ExitState{}, err
	}
	if current.Phase != "connected" {
		return current, nil
	}
	apply := func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockStoreExit(ctx); err != nil {
			return err
		}
		current, err := q.GetStoreExit(ctx)
		if err != nil {
			return err
		}
		if current.Phase != "connected" {
			return nil
		}
		// Under the store lock that arming an in-place domain also takes.
		if s.deps.ExitOriginGuard != nil {
			if err = s.deps.ExitOriginGuard(ctx, tx, id); err != nil {
				return err
			}
		}
		if err = q.BeginStoreExit(ctx); err != nil {
			return err
		}
		if err = q.RevokeStoreDevelopment(ctx); err != nil {
			return err
		}
		if err = q.SetEdgePaused(ctx, true); err != nil {
			return err
		}
		return q.InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{UserID: pgtype.UUID{Bytes: actor.UserID, Valid: actor.UserID != uuid.Nil}, Action: "store.disconnect_requested", ResourceType: "store", ResourceID: id.String(), Changes: []byte(`{"after":{"phase":"pending"}}`), Outcome: "succeeded"})
	}
	if s.deps.ExitGuard != nil {
		err = s.deps.ExitGuard(ctx, id, apply)
		if errors.Is(err, ErrInPlaceDomainConnected) {
			return ExitState{}, ErrInPlaceDomainConnected
		}
		if err != nil {
			return ExitState{}, errors.Join(ErrExitBlocked, err)
		}
	} else {
		err = s.inTxConnection(ctx, apply)
	}
	if err != nil {
		return ExitState{}, err
	}
	return s.Exit(ctx, id)
}
