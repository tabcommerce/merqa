package support

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	db "tabcommerce.io/domain/support/internal/supportdb"
)

type DutyCommand struct {
	Paused          bool
	ExpectedVersion int64
	IdempotencyKey  string
}

type DutySettings struct {
	Paused  bool  `json:"paused"`
	Version int64 `json:"version"`
}

type DutyBot struct {
	TokenID    uuid.UUID  `json:"token_id"`
	Name       string     `json:"name"`
	LastSyncAt *time.Time `json:"last_sync_at,omitempty"`
	ExpiresAt  time.Time  `json:"expires_at"`
	Stale      bool       `json:"stale"`
	Expiring   bool       `json:"expiring"`
	Expired    bool       `json:"expired"`
}

type WaitingConversation struct {
	ConversationID uuid.UUID `json:"conversation_id"`
	Since          time.Time `json:"since"`
	Mode           string    `json:"mode"`
}

type DutyStatus struct {
	DutySettings
	WaitingCount int64                 `json:"waiting_count"`
	Overdue      int64                 `json:"overdue"`
	Waiting      []WaitingConversation `json:"waiting"`
	Bots         []DutyBot             `json:"bots"`
}

// Duty takes one snapshot so the oldest threads and the count agree.
func (s *Service) Duty(ctx context.Context) (DutyStatus, error) {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return DutyStatus{}, err
	}
	defer tx.Rollback(context.Background())
	q := db.New(tx)
	current, err := q.GetDuty(ctx)
	if err != nil {
		return DutyStatus{}, err
	}
	summary, err := q.WaitingSummary(ctx)
	if err != nil {
		return DutyStatus{}, err
	}
	queue, err := q.WaitingList(ctx)
	if err != nil {
		return DutyStatus{}, err
	}
	tokens, err := q.DutyBots(ctx)
	if err != nil {
		return DutyStatus{}, err
	}
	d := DutyStatus{
		DutySettings: DutySettings{Paused: current.Paused, Version: current.Version},
		WaitingCount: summary.WaitingCount, Overdue: summary.Overdue,
		Waiting: make([]WaitingConversation, 0, len(queue)), Bots: make([]DutyBot, 0, len(tokens)),
	}
	for _, w := range queue {
		d.Waiting = append(d.Waiting, WaitingConversation{ConversationID: w.ConversationID, Since: w.Since.Time.UTC(), Mode: w.Mode})
	}
	for _, t := range tokens {
		b := DutyBot{TokenID: t.ID, Name: t.Name, ExpiresAt: t.ExpiresAt.Time.UTC(), Stale: t.Stale, Expiring: t.Expiring, Expired: t.Expired}
		if t.LastSyncAt.Valid {
			v := t.LastSyncAt.Time.UTC()
			b.LastSyncAt = &v
		}
		d.Bots = append(d.Bots, b)
	}
	return d, tx.Commit(ctx)
}

func (s *Service) SetDuty(ctx context.Context, owner uuid.UUID, c DutyCommand) (DutySettings, error) {
	if owner == uuid.Nil {
		return DutySettings{}, ErrForbidden
	}
	if c.ExpectedVersion < 0 || !validKey(c.IdempotencyKey) {
		return DutySettings{}, ErrInvalid
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return DutySettings{}, err
	}
	defer tx.Rollback(context.Background())
	q := db.New(tx)
	v, err := q.ChangeDuty(ctx, db.ChangeDutyParams{Paused: c.Paused, Version: c.ExpectedVersion})
	if errors.Is(err, pgx.ErrNoRows) {
		r, err := q.DutyReceipt(ctx, db.DutyReceiptParams{ActorID: owner, ClientKey: c.IdempotencyKey})
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (r.Version-1 != c.ExpectedVersion || r.Paused != c.Paused) {
			return DutySettings{}, ErrConflict
		}
		return DutySettings{Paused: r.Paused, Version: r.Version}, err
	}
	if err != nil {
		return DutySettings{}, err
	}
	n, err := q.SaveDutyReceipt(ctx, db.SaveDutyReceiptParams{ActorID: owner, ClientKey: c.IdempotencyKey, Paused: c.Paused, Version: v})
	if err != nil {
		return DutySettings{}, err
	}
	if n != 1 {
		return DutySettings{}, ErrConflict
	}
	if !c.Paused {
		if err = q.WakeAfterResume(ctx); err != nil {
			return DutySettings{}, err
		}
	}
	return DutySettings{Paused: c.Paused, Version: v}, tx.Commit(ctx)
}

// BotAvailable reports recent queue activity without exposing credentials to staff.
func (s *Service) BotAvailable(ctx context.Context) (bool, error) {
	return db.New(s.db).BotAvailable(ctx)
}

// RecordSync observes a successful pending-queue read, never a webhook acknowledgment.
func (s *Service) RecordSync(ctx context.Context, tokenID uuid.UUID) error {
	return db.New(s.db).RecordSync(ctx, tokenID)
}

// DutyPublisher queues a store alert within the transaction that marks the
// incident. Never contact a webhook directly from this transaction.
type DutyPublisher func(context.Context, pgx.Tx, string) error

// CheckDuty folds concurrent detections into one activity notification per
// batch and reason. An enqueue error rolls back the markers as well.
func (s *Service) CheckDuty(ctx context.Context, publish DutyPublisher) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := db.New(tx)
		for _, a := range []struct {
			reason string
			record func(context.Context) (int64, error)
		}{{"overdue", q.AlertOverdue}, {"offline", q.AlertStale}, {"expiring", q.AlertExpiring}, {"expired", q.AlertExpired}} {
			n, err := a.record(ctx)
			if err != nil {
				return err
			}
			if n > 0 && publish != nil {
				if err = publish(ctx, tx, a.reason); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
