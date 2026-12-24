package externalapps

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5/pgtype"
	"log/slog"
	"maps"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
)

type AppReleaseStatus struct {
	Revision        int64  `json:"revision"`
	Generation      int64  `json:"generation"`
	Version         string `json:"version"`
	Sequence        int64  `json:"sequence"`
	PreviousVersion string `json:"previous_version"`
	Paused          bool   `json:"paused"`
}

func (s *Service) rebindRelease(ctx context.Context, q *sqlc.Queries, app sqlc.ExternalApp, next *externalapp.Registry, manifest []byte) error {
	old, err := externalapp.Capabilities(app.ClientID, app.Metadata, s.fetch.development)
	if err != nil || old.Registry == nil || next == nil || *old.Registry != *next {
		return q.DeleteAppRelease(ctx, app.ID)
	}
	return q.RebindAppRelease(ctx, sqlc.RebindAppReleaseParams{AppID: app.ID, ManifestDigest: manifest})
}

func (s *Service) wakeReleases(id uuid.UUID) {
	select {
	case s.releaseWake <- id:
	default:
	}
}

// RunUpdates reads only approved local snapshots. A missed wake is retried by
// the periodic scan. No registry request runs on the page or OAuth request path.
func (s *Service) RunUpdates(ctx context.Context) {
	scan := time.NewTimer(0)
	defer scan.Stop()
	update := func(id uuid.UUID) {
		limited, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if err := s.syncRelease(limited, id, externalapp.FetchRelease); err != nil && ctx.Err() == nil && !errors.Is(err, ErrConflict) && !errors.Is(err, ErrNotFound) {
			slog.Warn("extension sync failed, keeping current release", "installation", id)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-s.releaseWake:
			update(id)
		case <-scan.C:
			ids, err := sqlc.New(s.db).AppReleaseCandidates(ctx)
			if err != nil {
				scan.Reset(time.Minute)
				continue
			}
			for _, id := range ids {
				if ctx.Err() != nil {
					return
				}
				update(id)
			}
			scan.Reset(6 * time.Hour)
		}
	}
}

type releaseFetcher func(context.Context, externalapp.Registry, string, bool) (externalapp.Release, error)

func (s *Service) source(ctx context.Context, q *sqlc.Queries, id uuid.UUID) (sqlc.AppReleaseSourceRow, *externalapp.Registry, error) {
	row, err := q.AppReleaseSource(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, nil, ErrNotFound
	}
	if err != nil {
		return row, nil, err
	}
	settings, err := externalapp.Capabilities(row.ClientID, row.Metadata, s.fetch.development)
	return row, settings.Registry, err
}

func (s *Service) syncRelease(ctx context.Context, id uuid.UUID, fetch releaseFetcher) error {
	snap, src, err := s.source(ctx, sqlc.New(s.db), id)
	if err != nil || src == nil || snap.Paused {
		return err
	}
	next, err := fetch(ctx, *src, snap.ClientID, s.fetch.development)
	if err != nil {
		return err
	}
	if next.ClientID != snap.ClientID || next.Validate(s.fetch.development) != nil {
		return externalapp.ErrRelease
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockIntegrationStore(ctx); err != nil {
			return err
		}
		return s.editRelease(ctx, q, id, snap.Revision, snap.Generation, func(r *sqlc.SaveAppReleaseParams) (bool, error) {
			if !bytes.Equal(snap.ManifestDigest, r.ManifestDigest) || r.Paused {
				return false, ErrConflict
			}
			if next.Sequence < r.HighWater {
				return false, ErrConflict
			}
			if next.Sequence == r.HighWater {
				var old externalapp.Release
				if json.Unmarshal(r.Active, &old) != nil {
					return false, ErrConflict
				}
				if old.Sequence != next.Sequence || old.Version != next.Version || old.AssetURL != next.AssetURL || !maps.Equal(old.Files, next.Files) {
					return false, ErrConflict
				}
				return false, nil
			}
			r.Previous, r.Active, r.HighWater = r.Active, raw, next.Sequence
			return true, nil
		})
	})
}

// Always recheck the installation under the same lock used by OAuth after
// downloading. Revocation, replacement and owner rollback win over stale work.
func (s *Service) editRelease(ctx context.Context, q *sqlc.Queries, id uuid.UUID, revision, generation int64, edit func(*sqlc.SaveAppReleaseParams) (bool, error)) error {
	if _, err := q.LockExternalAppByID(ctx, id); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	snap, src, err := s.source(ctx, q, id)
	if err != nil {
		return err
	}
	if src == nil || snap.Revision != revision || snap.Generation != generation {
		return ErrConflict
	}
	p := sqlc.SaveAppReleaseParams{AppID: id, ManifestDigest: snap.ManifestDigest}
	if generation != 0 {
		r, err := q.CachedAppRelease(ctx, id)
		if err != nil {
			return err
		}
		if !bytes.Equal(r.ManifestDigest, snap.ManifestDigest) {
			return ErrConflict
		}
		p.Active, p.Previous, p.HighWater, p.Paused = r.Active, r.Previous, r.HighWater, r.Paused
	}
	save, err := edit(&p)
	if err != nil || !save {
		return err
	}
	return q.SaveAppRelease(ctx, p)
}

func (s *Service) ReleaseStatus(ctx context.Context, user, id uuid.UUID) (AppReleaseStatus, error) {
	var status AppReleaseStatus
	q := sqlc.New(s.db)
	if err := requireOwner(ctx, q, user); err != nil {
		return status, err
	}
	return s.releaseStatus(ctx, q, id)
}

func (s *Service) releaseStatus(ctx context.Context, q *sqlc.Queries, id uuid.UUID) (AppReleaseStatus, error) {
	var status AppReleaseStatus
	snap, src, err := s.source(ctx, q, id)
	if err != nil {
		return status, err
	}
	if src == nil {
		return status, ErrNotFound
	}
	status.Revision = snap.Revision
	if snap.Generation == 0 {
		return status, nil
	}
	r, err := q.CachedAppRelease(ctx, id)
	if err != nil {
		return status, err
	}
	if !bytes.Equal(r.ManifestDigest, snap.ManifestDigest) {
		return status, ErrConflict
	}
	var active, previous externalapp.Release
	if json.Unmarshal(r.Active, &active) != nil || len(r.Previous) > 0 && json.Unmarshal(r.Previous, &previous) != nil {
		return status, ErrConflict
	}
	status.Generation, status.Paused = r.Generation, r.Paused
	status.Version, status.Sequence, status.PreviousVersion = active.Version, active.Sequence, previous.Version
	return status, nil
}

type releaseReceipt struct {
	InstallationID uuid.UUID        `json:"installation_id"`
	Revision       int64            `json:"expected_revision"`
	Generation     int64            `json:"expected_generation"`
	Action         string           `json:"operation"`
	Result         AppReleaseStatus `json:"result"`
}

func (s *Service) ChangeRelease(ctx context.Context, user, id uuid.UUID, revision, generation int64, action, key string) (AppReleaseStatus, error) {
	var result AppReleaseStatus
	if user == uuid.Nil {
		return result, ErrOwner
	}
	if key == "" || len(key) > 96 {
		return result, ErrConflict
	}
	command := releaseReceipt{InstallationID: id, Revision: revision, Generation: generation, Action: action}
	resourceID := hex.EncodeToString(digest(user.String() + "/" + key))
	var notify bool
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockIntegrationStore(ctx); err != nil {
			return err
		}
		if err := requireOwner(ctx, q, user); err != nil {
			return err
		}
		b, err := q.ReleaseReceipt(ctx, resourceID)
		if err == nil {
			var prior releaseReceipt
			if json.Unmarshal(b, &prior) != nil {
				return ErrConflict
			}
			result, prior.Result = prior.Result, AppReleaseStatus{}
			if prior != command {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		err = s.editRelease(ctx, q, id, revision, generation, func(r *sqlc.SaveAppReleaseParams) (bool, error) {
			if action == "check" && !r.Paused {
				return false, nil
			}
			if generation == 0 {
				return false, ErrConflict
			}
			switch action {
			case "rollback":
				if len(r.Previous) == 0 || r.Paused {
					return false, ErrConflict
				}
				r.Active, r.Previous = r.Previous, r.Active
				r.Paused = true
			case "pause":
				if r.Paused {
					return false, nil
				}
				r.Paused = true
			case "resume":
				if !r.Paused {
					return false, nil
				}
				var active externalapp.Release
				if json.Unmarshal(r.Active, &active) != nil {
					return false, ErrConflict
				}
				if active.Sequence < r.HighWater {
					r.Active, r.Previous = r.Previous, r.Active
				}
				r.Paused = false
			default:
				return false, ErrConflict
			}
			return true, nil
		})
		if err != nil {
			return err
		}
		result, err = s.releaseStatus(ctx, q, id)
		if err != nil {
			return err
		}
		command.Result = result
		changes, err := json.Marshal(command)
		if err != nil {
			return err
		}
		notify = action == "resume" || action == "check"
		return q.InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{UserID: pgtype.UUID{Bytes: user, Valid: true}, Action: "app_release." + action, ResourceType: "app_release_command", ResourceID: resourceID, Changes: changes, Outcome: "succeeded"})
	})
	if err != nil {
		return AppReleaseStatus{}, err
	}
	if notify {
		s.wakeReleases(id)
	}
	return result, nil
}
