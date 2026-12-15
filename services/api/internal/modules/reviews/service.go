// Package reviews is the store's built-in product reviews for the Admin: moderation, replies,
// file imports (CSV and Judge.me), attachments and the invitation policy. The store's own tables are
// the review authority.
package reviews

import (
	"context"
	"crypto/rand"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"

	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/sealedbox"
	"time"
)

var ErrConflict = errors.New("review settings changed; reload before saving")

type Deps struct {
	DB            *pgxpool.Pool
	Key           *sealedbox.PrivateKey
	StorefrontKey sealedbox.PublicKey
	Now           func() time.Time
	Audit         *audit.Log
	// Sender sends an invitation a merchant sends by hand, through the store's verified email provider.
	Sender interface {
		Send(context.Context, email.Config, email.Message) (email.Result, error)
	}

	PrivateMedia assetstore.R2
	// IncludeServicePauses: a paused store's storefront does not answer review links (cloud).
	IncludeServicePauses bool
}
type Service struct {
	deps        Deps
	importMedia *MediaIssuer
}

func (s *Service) SetImportMedia(issuer MediaIssuer) { s.importMedia = &issuer }

func New(d Deps) *Service { return &Service{deps: d} }

type Settings struct {
	Enabled   bool  `json:"enabled"`
	DelayDays int32 `json:"delay_days" minimum:"1" maximum:"90"`
	Version   int64 `json:"version" minimum:"1"`
	// ReminderDays sends one reminder that many days after the first invitation (0: off).
	ReminderDays int32 `json:"reminder_days" minimum:"0" maximum:"30"`
}

func (s *Service) Settings(ctx context.Context, store uuid.UUID) (Settings, error) {
	row, err := s.ensureKeys(ctx, store)
	if err != nil {
		return Settings{}, err
	}
	return policySettings(row), nil
}
func policySettings(row sqlc.ReviewSetting) Settings {
	return Settings{Enabled: row.Enabled, DelayDays: row.DelayDays, Version: row.Version, ReminderDays: row.ReminderDays}
}
func (s *Service) ensureKeys(ctx context.Context, store uuid.UUID) (sqlc.ReviewSetting, error) {
	q := sqlc.New(s.deps.DB)
	row, err := q.GetReviewSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		key := make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return sqlc.ReviewSetting{}, err
		}
		admin, err := s.deps.Key.Public().Seal(key)
		if err != nil {
			return sqlc.ReviewSetting{}, err
		}
		front, err := s.deps.StorefrontKey.Seal(key)
		if err != nil {
			return sqlc.ReviewSetting{}, err
		}
		if err = q.CreateReviewSettings(ctx, sqlc.CreateReviewSettingsParams{AdminKey: admin, StorefrontKey: front}); err != nil {
			return sqlc.ReviewSetting{}, err
		}
		row, err = q.GetReviewSettings(ctx)
	}
	return row, err
}
func (s *Service) SaveSettings(ctx context.Context, store uuid.UUID, in Settings) (Settings, error) {
	if _, err := s.Settings(ctx, store); err != nil {
		return Settings{}, err
	}
	row, err := sqlc.New(s.deps.DB).UpdateReviewSettings(ctx, sqlc.UpdateReviewSettingsParams{Enabled: in.Enabled, DelayDays: in.DelayDays, Version: in.Version, ReminderDays: in.ReminderDays})
	if errors.Is(err, pgx.ErrNoRows) {
		return Settings{}, ErrConflict
	}
	if err != nil {
		return Settings{}, err
	}
	return policySettings(row), nil
}
