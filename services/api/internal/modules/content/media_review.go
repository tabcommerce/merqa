package content

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// A review identifies an object without disclosing credentials, local paths
// or file names. The token ceases to be valid as soon as the review closes.
type MediaCleanupReview struct {
	Generation      uuid.UUID `json:"generation"`
	ReviewToken     uuid.UUID `json:"review_token"`
	Operation       string    `json:"operation" enum:"delete,upload"`
	Reason          string    `json:"reason" enum:"storage_changed,retry_exhausted"`
	Backend         string    `json:"backend" enum:"local,r2,s3"`
	StorageRevision uuid.UUID `json:"storage_revision"`
	KeyDigest       string    `json:"key_digest"`
	Attempts        int32     `json:"attempts"`
	BlockedAt       time.Time `json:"blocked_at"`
}

type MediaCleanupDecision struct {
	ReviewToken uuid.UUID `json:"review_token"`
	Decision    string    `json:"decision" enum:"retry_verified,retain_obsolete_backend,retain_manually_managed"`
}

func (s *Service) MediaCleanupReviews(ctx context.Context, after uuid.UUID) ([]MediaCleanupReview, error) {
	rows, err := sqlc.New(s.deps.DB).ListMediaCleanupReviews(ctx, after)
	if err != nil {
		return nil, err
	}
	out := make([]MediaCleanupReview, 0, len(rows))
	for _, r := range rows {
		kind, _, _ := strings.Cut(r.Backend, ":")
		out = append(out, MediaCleanupReview{
			Generation: r.Generation, ReviewToken: r.Lease, Operation: r.Operation, Reason: r.ReviewReason,
			Backend: kind, StorageRevision: r.StorageRevision, KeyDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(r.StorageKey))),
			Attempts: r.Attempts, BlockedAt: r.LeaseUntil,
		})
	}
	return out, nil
}

func (s *Service) ResolveMediaCleanupReview(ctx context.Context, actor audit.Actor, generation uuid.UUID, in MediaCleanupDecision) error {
	if actor.UserID == uuid.Nil || actor.SupportName != "" || actor.IntegrationID != uuid.Nil {
		return &adminerr.Error{Status: 403, Code: "media_review_forbidden", Message: "A store user must review cleanup."}
	}
	switch in.Decision {
	case "retry_verified", "retain_obsolete_backend", "retain_manually_managed":
	default:
		return &adminerr.Error{Status: 422, Message: "Choose a cleanup decision."}
	}
	r, err := sqlc.New(s.deps.DB).GetMediaCleanupReview(ctx, sqlc.GetMediaCleanupReviewParams{Generation: generation, Lease: in.ReviewToken})
	if errors.Is(err, pgx.ErrNoRows) {
		return &adminerr.ConflictError{}
	}
	if err != nil {
		return err
	}
	if in.Decision == "retry_verified" {
		if s.deps.Library == nil {
			return &adminerr.ConflictError{}
		}
		if err = s.deps.Library.VerifyCleanupStorage(ctx, actor.StoreID, r.StorageRevision, r.Backend); err != nil {
			return err
		}
	}
	// Authorize and attest one generation only. A stale token cannot
	// acknowledge a later failure of the same key. No storage I/O here.
	return pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var n int64
		var e error
		if in.Decision == "retry_verified" {
			n, e = q.RequeueMediaCleanup(ctx, sqlc.RequeueMediaCleanupParams{Generation: generation, Lease: in.ReviewToken})
		} else {
			n, e = q.RetainMediaCleanup(ctx, sqlc.RetainMediaCleanupParams{Generation: generation, Lease: in.ReviewToken})
		}
		if e != nil {
			return e
		}
		if n != 1 {
			return &adminerr.ConflictError{}
		}
		changes, e := json.Marshal(map[string]any{"v": 2, "before": map[string]any{"attempts": r.Attempts, "storage_changed": r.ReviewReason == "storage_changed"}})
		if e != nil {
			return e
		}
		return q.InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{UserID: pgtype.UUID{Bytes: actor.UserID, Valid: true}, Action: "media.cleanup_" + in.Decision, ResourceType: "media_cleanup", ResourceID: generation.String(), Outcome: "succeeded", Changes: changes})
	})
}
