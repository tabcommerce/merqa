// Package operator authorizes and audits instance font catalog writes.
package operator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var (
	ErrUnauthorized = errors.New("operator: sign in again")
	ErrForbidden    = errors.New("operator: your role cannot do this")
	ErrReason       = errors.New("operator: give a reason")
)

// Actor is the operator behind a catalog write.
type Actor struct {
	ID    uuid.UUID
	Email string
	Role  string
}

// Instance resolves the token holder to the installation’s audit identity.
func Instance(ctx context.Context, db sqlc.DBTX) (Actor, error) {
	row, err := sqlc.New(db).EnsureInstanceOperator(ctx)
	if err != nil {
		return Actor{}, fmt.Errorf("instance operator: %w", err)
	}
	return Actor{ID: row.ID, Email: row.Email, Role: row.Role}, nil
}

// Require checks a catalog write: operators only, and a consequential one needs a reason.
func Require(actor Actor, consequential bool, reason string) error {
	if actor.Role != "operator" {
		return ErrForbidden
	}
	if consequential && utf8.RuneCountInString(strings.TrimSpace(reason)) < 3 {
		return ErrReason
	}
	return nil
}

type refusalKey struct{}

// TrackRefusal lets the HTTP boundary fill in refusals that an operation has
// not already recorded with more specific detail.
func TrackRefusal(ctx context.Context) context.Context {
	return context.WithValue(ctx, refusalKey{}, new(atomic.Bool))
}

// RefusalRecorded reports whether an operation already recorded its own refusal.
func RefusalRecorded(ctx context.Context) bool {
	recorded, _ := ctx.Value(refusalKey{}).(*atomic.Bool)
	return recorded != nil && recorded.Load()
}

// Audit records the outcome of an instance font catalog write.
func Audit(ctx context.Context, db sqlc.DBTX, actor Actor, action, kind, id, reason string, outcome error) error {
	params := sqlc.InsertOpsAuditParams{
		Scope: "platform", StaffID: pgtype.UUID{Bytes: actor.ID, Valid: actor.ID != uuid.Nil},
		StaffEmail: actor.Email, Action: action, TargetType: kind, TargetID: id,
		Reason: strings.TrimSpace(reason), Changes: []byte("null"), Outcome: "succeeded",
	}
	if outcome != nil {
		params.Outcome = "failed"
		params.Error = pgtype.Text{String: outcome.Error(), Valid: true}
	}
	if err := sqlc.New(db).InsertOpsAudit(ctx, params); err != nil {
		return fmt.Errorf("operator audit: %w", err)
	}
	if recorded, _ := ctx.Value(refusalKey{}).(*atomic.Bool); outcome != nil && recorded != nil {
		recorded.Store(true)
	}
	return nil
}
