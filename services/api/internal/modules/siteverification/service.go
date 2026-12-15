// Package siteverification manages a store's public domain verification tags.
package siteverification

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	tags "tabcommerce.io/domain/siteverification"
)

var ErrDuplicate = errors.New("This verification tag is already saved.")
var ErrLimit = errors.New("This platform already has five verification tags.")
var ErrMissing = errors.New("This verification tag does not exist.")

type VerificationTagRecord struct {
	ID       uuid.UUID `json:"id"`
	Platform string    `json:"platform"`
	Name     string    `json:"name"`
	Content  string    `json:"content"`
}
type Service struct{ db *pgxpool.Pool }

func New(db *pgxpool.Pool) *Service { return &Service{db: db} }

func (s *Service) List(ctx context.Context, store uuid.UUID) ([]VerificationTagRecord, error) {
	rows, err := sqlc.New(s.db).ListVerificationTags(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]VerificationTagRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, VerificationTagRecord{r.ID, tags.Platform(r.Name), r.Name, r.Content})
	}
	return out, nil
}

// Manual edits share the lock held by StartTracking when it merges a fresh scan.
func (s *Service) edit(ctx context.Context, actor audit.Actor, action string, change func(*sqlc.Queries) (uuid.UUID, error)) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockMetaConversions(ctx); err != nil {
			return err
		}
		id, err := change(q)
		if err != nil {
			return err
		}
		if err = q.InvalidateVerificationPages(ctx); err != nil {
			return err
		}
		return q.InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{UserID: pgtype.UUID{Bytes: actor.UserID, Valid: true}, Action: action, ResourceType: "site_verification_tag", ResourceID: id.String(), Changes: []byte(`{"v":2}`), Outcome: "succeeded"})
	})
}
func (s *Service) Add(ctx context.Context, actor audit.Actor, platform, value string) (VerificationTagRecord, error) {
	var out VerificationTagRecord
	tag, err := tags.Parse(platform, value)
	if err != nil {
		return out, err
	}
	err = s.edit(ctx, actor, "site_verification.add", func(q *sqlc.Queries) (uuid.UUID, error) {
		existing, err := q.ListVerificationTags(ctx)
		if err != nil {
			return uuid.Nil, err
		}
		count := 0
		for _, r := range existing {
			if r.Name != tag.Name {
				continue
			}
			if r.Content == tag.Content {
				return uuid.Nil, ErrDuplicate
			}
			count++
		}
		if count >= tags.PerPlatform {
			return uuid.Nil, ErrLimit
		}
		raw, err := json.Marshal([]tags.Tag{tag})
		if err != nil {
			return uuid.Nil, err
		}
		rows, err := q.AddVerificationTags(ctx, raw)
		if err != nil {
			return uuid.Nil, err
		}
		if len(rows) != 1 {
			return uuid.Nil, errors.New("verification insert returned an unexpected row count")
		}
		out = VerificationTagRecord{rows[0].ID, tags.Platform(tag.Name), tag.Name, tag.Content}
		return out.ID, nil
	})
	return out, err
}
func (s *Service) Remove(ctx context.Context, actor audit.Actor, id uuid.UUID) error {
	return s.edit(ctx, actor, "site_verification.remove", func(q *sqlc.Queries) (uuid.UUID, error) {
		n, err := q.RemoveVerificationTag(ctx, id)
		if err == nil && n == 0 {
			return uuid.Nil, ErrMissing
		}
		return id, err
	})
}
