package support

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	db "tabcommerce.io/domain/support/internal/supportdb"
)

type Settings struct {
	InstallationID string `json:"installation_id,omitempty" format:"uuid"`
	Enabled        bool   `json:"enabled"`
	Version        int64  `json:"version"`
}

type SettingsCommand struct {
	InstallationID  string
	Enabled         bool
	ExpectedVersion int64
	IdempotencyKey  string
}

func (s *Service) Settings(ctx context.Context) (Settings, error) {
	row, err := db.New(s.db).Settings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return Settings{}, nil
	}
	return Settings{InstallationID: row.InstallationID, Enabled: row.Enabled, Version: row.Version}, err
}

func (s *Service) UpdateSettings(ctx context.Context, owner uuid.UUID, c SettingsCommand) (Settings, error) {
	if owner == uuid.Nil {
		return Settings{}, ErrForbidden
	}
	if c.ExpectedVersion < 0 || !validKey(c.IdempotencyKey) {
		return Settings{}, ErrInvalid
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Settings{}, err
	}
	defer tx.Rollback(context.Background())
	q := db.New(tx)
	// The singleton key (creation) or version predicate (update) serializes
	// concurrent writers. A retry can only succeed through its original receipt.
	if c.InstallationID != "" {
		id, err := uuid.Parse(c.InstallationID)
		if !c.Enabled || err != nil || id == uuid.Nil || id.String() != c.InstallationID {
			return Settings{}, ErrInvalid
		}
		// A concurrent revocation must either close the new setting or win
		// before the link is validated. Always lock the app before settings.
		if _, err = q.LockSupportInstallation(ctx, id); errors.Is(err, pgx.ErrNoRows) {
			return Settings{}, ErrConflict
		} else if err != nil {
			return Settings{}, err
		}
	}
	independent := c.Enabled && c.InstallationID == ""
	var version int64
	if c.ExpectedVersion == 0 {
		version, err = q.CreateSettings(ctx, db.CreateSettingsParams{SupportEnabled: independent, Link: c.InstallationID})
	} else {
		version, err = q.ChangeSettings(ctx, db.ChangeSettingsParams{SupportEnabled: independent, Link: c.InstallationID, Version: c.ExpectedVersion})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		prev, err := q.SettingsReceipt(ctx, db.SettingsReceiptParams{ActorID: owner, ClientKey: c.IdempotencyKey})
		if errors.Is(err, pgx.ErrNoRows) {
			return Settings{}, ErrConflict
		}
		if err != nil {
			return Settings{}, err
		}
		if prev.Link != c.InstallationID || prev.Enabled != c.Enabled || prev.ExpectedVersion != c.ExpectedVersion {
			return Settings{}, ErrConflict
		}
		return Settings{InstallationID: prev.Link, Enabled: prev.Enabled, Version: prev.Version}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	n, err := q.RecordSettings(ctx, db.RecordSettingsParams{
		Link: c.InstallationID, ActorID: owner, ClientKey: c.IdempotencyKey, ExpectedVersion: c.ExpectedVersion,
		Enabled: c.Enabled, Version: version,
	})
	if err != nil {
		return Settings{}, err
	}
	if n != 1 {
		return Settings{}, ErrConflict
	}
	if err := tx.Commit(ctx); err != nil {
		return Settings{}, err
	}
	return Settings{InstallationID: c.InstallationID, Enabled: c.Enabled, Version: version}, nil
}
