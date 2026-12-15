// Package themesnapshots captures private 1280x800 desktop preview screenshots
// for store themes using Cloudflare Browser Rendering and stores them in the
// private theme object bucket. All external network I/O runs strictly outside
// PostgreSQL transactions and locks.
package themesnapshots

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	cloudsqlc "tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/cfbrowser"
	"tabcommerce.io/platform/config"
	platformdb "tabcommerce.io/platform/db"
)

const (
	defaultBatchLimit = 4
	maxAttempts       = 4
	captureLease      = 3 * time.Minute
	previewTTL        = 2 * time.Minute
	requeueDelay      = 15 * time.Second
)

var tokenEncoding = base32.HexEncoding.WithPadding(base32.NoPadding)

type Capturer interface {
	CaptureTrustedDesktop(ctx context.Context, rawURL string) (cfbrowser.Image, error)
}

type Service struct {
	DB            *pgxpool.Pool
	Objects       *assetstore.ThemeObjects
	Browser       *cfbrowser.Client
	Capturer      Capturer
	PreviewOrigin string
	Now           func() time.Time
}

func (s *Service) capturer() Capturer {
	if s.Capturer != nil {
		return s.Capturer
	}
	if s.Browser != nil && s.Browser.Configured() {
		return s.Browser
	}
	return nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

func (s *Service) Run(ctx context.Context) error {
	return s.RunBatch(ctx, defaultBatchLimit)
}

func (s *Service) RunBatch(ctx context.Context, limit int) error {
	cap := s.capturer()
	if _, err := config.ParsePreview(s.PreviewOrigin, "", ""); s.DB == nil || s.Objects == nil || cap == nil || err != nil {
		return nil
	}
	if limit < 1 {
		limit = defaultBatchLimit
	}
	now := s.now()
	q := cloudsqlc.New(s.DB)
	if err := q.SeedMissingThemeSnapshots(ctx, cloudsqlc.SeedMissingThemeSnapshotsParams{
		Now:        pgtype.Timestamptz{Time: now, Valid: true},
		BatchLimit: int32(limit),
	}); err != nil {
		return err
	}
	claimed, err := q.ClaimDueThemeSnapshots(ctx, cloudsqlc.ClaimDueThemeSnapshotsParams{
		Now:         pgtype.Timestamptz{Time: now, Valid: true},
		MaxAttempts: maxAttempts,
		BatchLimit:  int32(limit),
		LeaseUntil:  pgtype.Timestamptz{Time: now.Add(captureLease), Valid: true},
	})
	if err != nil {
		return err
	}
	var errs []error
	for _, item := range claimed {
		if ctx.Err() != nil {
			break
		}
		if err := s.captureOne(ctx, cap, item); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Service) captureOne(ctx context.Context, cap Capturer, item cloudsqlc.ClaimDueThemeSnapshotsRow) error {
	rawToken := make([]byte, 20)
	if _, err := rand.Read(rawToken); err != nil {
		return err
	}
	token := strings.ToLower(tokenEncoding.EncodeToString(rawToken))
	hash := sha256.Sum256([]byte(token))
	now := s.now()

	q := cloudsqlc.New(s.DB)
	sessionID, err := q.CreateSnapshotPreviewSession(ctx, cloudsqlc.CreateSnapshotPreviewSessionParams{ThemeID: item.ThemeID, TokenHash: hash[:], ExpiresAt: now.Add(previewTTL)})
	if err != nil {
		return s.recordFailure(ctx, item, "preview_session_failed", err)
	}
	defer func() {
		_ = cloudsqlc.New(s.DB).DeleteSnapshotPreviewSession(context.WithoutCancel(ctx), sessionID)
	}()

	_, previewURL := config.PreviewURL(s.PreviewOrigin, token)
	capCtx, capCancel := context.WithTimeout(ctx, 35*time.Second)
	img, err := cap.CaptureTrustedDesktop(capCtx, previewURL)
	capCancel()
	if err != nil {
		return s.recordFailure(ctx, item, classifyError(err), err)
	}

	ref, leaseEnd, err := s.stageSnapshotObject(ctx, img.Body)
	if err != nil {
		return s.recordFailure(ctx, item, "snapshot_storage_failed", err)
	}

	if err := s.commitSnapshot(ctx, item, ref.Generation, leaseEnd, img.ContentType); err != nil {
		return s.recordFailure(ctx, item, "snapshot_commit_failed", err)
	}
	return nil
}

func (s *Service) stageSnapshotObject(ctx context.Context, body []byte) (assetstore.ThemeObjectRef, pgtype.Timestamptz, error) {
	ref := assetstore.NewThemeObjectRef(assetstore.ThemeSnapshot, body)
	q := cloudsqlc.New(s.DB)
	row, err := q.ReserveThemeSnapshotObject(ctx, cloudsqlc.ReserveThemeSnapshotObjectParams{
		Sha256: ref.Hash[:],
		Size:   ref.Size,
	})
	if err != nil {
		return ref, pgtype.Timestamptz{}, err
	}
	ref.Generation = row.ID
	lease := pgtype.Timestamptz{Time: row.ProtectedUntil, Valid: true}
	if err := s.Objects.Put(ctx, ref, body); err != nil {
		return ref, lease, err
	}
	n, err := q.VerifyThemeSnapshotObject(ctx, cloudsqlc.VerifyThemeSnapshotObjectParams{
		ID:       row.ID,
		LeaseEnd: lease,
	})
	if err != nil {
		return ref, lease, err
	}
	if n != 1 {
		return ref, lease, errors.New("themesnapshots: object lease expired before verification")
	}
	return ref, lease, nil
}

func (s *Service) commitSnapshot(ctx context.Context, item cloudsqlc.ClaimDueThemeSnapshotsRow, objectID uuid.UUID, leaseEnd pgtype.Timestamptz, contentType string) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := cloudsqlc.New(tx)
	if _, err := q.LockThemeSnapshotObject(ctx, cloudsqlc.LockThemeSnapshotObjectParams{
		ID:       objectID,
		LeaseEnd: leaseEnd,
	}); errors.Is(err, pgx.ErrNoRows) {
		return errors.New("themesnapshots: snapshot object lease expired")
	} else if err != nil {
		return err
	}
	now := s.now()
	if _, err := q.CommitThemeSnapshot(ctx, cloudsqlc.CommitThemeSnapshotParams{ThemeID: item.ThemeID, ObjectID: objectID, ContentType: contentType, CapturedVersion: item.ThemeVersion, Now: pgtype.Timestamptz{Time: now, Valid: true}, RequeueAt: pgtype.Timestamptz{Time: now.Add(requeueDelay), Valid: true}}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) recordFailure(ctx context.Context, item cloudsqlc.ClaimDueThemeSnapshotsRow, reason string, cause error) error {
	if platformdb.SessionTimeoutCode(cause) != "" {
		return cause
	} // The capture lease makes this item due again without spending an attempt.
	now := s.now()
	next := now.Add(backoffForAttempt(int(item.Attempts) + 1))
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := cloudsqlc.New(s.DB).FailThemeSnapshot(saveCtx, cloudsqlc.FailThemeSnapshotParams{ThemeID: item.ThemeID, LastError: reason, NextAttemptAt: pgtype.Timestamptz{Time: next, Valid: true}, Now: pgtype.Timestamptz{Time: now, Valid: true}}); err != nil {
		return fmt.Errorf("record snapshot failure: %w", err)
	}
	return nil
}

func backoffForAttempt(attempt int) time.Duration {
	switch attempt {
	case 1:
		return time.Minute
	case 2:
		return 5 * time.Minute
	case 3:
		return 15 * time.Minute
	default:
		return time.Hour
	}
}

func classifyError(err error) string {
	switch {
	case errors.Is(err, cfbrowser.ErrInvalidURL):
		return "invalid_preview_url"
	case errors.Is(err, cfbrowser.ErrInvalidImage):
		return "invalid_screenshot"
	case errors.Is(err, cfbrowser.ErrNotConfigured):
		return "browser_not_configured"
	default:
		return "browser_capture_unavailable"
	}
}
