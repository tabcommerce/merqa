package reviews

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/assetstore"
)

var (
	ErrMediaAuthority   = errors.New("review media authority unavailable")
	ErrMediaEntitlement = errors.New("paid review media allowance required")
	ErrMediaQuota       = errors.New("shared media byte allowance exceeded")
	ErrMediaSlots       = errors.New("review attachment limit reached")
	ErrMediaConflict    = errors.New("review upload request already used")
	ErrMediaExpired     = errors.New("review upload is no longer writable")
	ErrMediaUpload      = model.ErrInvalidMedia
)

// MediaAuthority comes from the signed-in member's store or a verified buyer
// purchase, never from upload JSON.
type MediaAuthority struct {
	StoreID, SourceID uuid.UUID
	ReviewID          int64
	draftBinding      string
	draftProduct      int64
	draftUntil        time.Time
}

type MediaUploadRequest struct {
	RequestID   uuid.UUID `json:"request_id"`
	ContentType string    `json:"content_type"`
	Length      int64     `json:"content_length"`
	SHA256      string    `json:"sha256"`
}

func DecodeMediaUploadRequest(body []byte) (MediaUploadRequest, error) {
	var r MediaUploadRequest
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if len(body) > 2048 || d.Decode(&r) != nil || d.Decode(new(any)) != io.EOF {
		return MediaUploadRequest{}, ErrMediaUpload
	}
	return r, nil
}

type MediaUploadGrant struct {
	ID        uuid.UUID         `json:"upload_id"`
	State     string            `json:"state"`
	ExpiresAt time.Time         `json:"expires_at"`
	PutURL    string            `json:"put_url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

type MediaIssuer struct {
	DB *pgxpool.Pool `json:"-"`
	// Quota is billing.Service.MerchantMediaQuota, not a request-supplied limit.
	Quota func(context.Context, uuid.UUID) (int64, error) `json:"-"`
	// TxLimit locks the current entitlement in the reservation transaction. No policy means no grant.
	TxLimit func(context.Context, pgx.Tx, uuid.UUID) (int64, error) `json:"-"`
	Stage   assetstore.R2                                           `json:"-"`
	Now     func() time.Time                                        `json:"-"`
}

func (i MediaIssuer) now() time.Time {
	if i.Now != nil {
		return i.Now().UTC()
	}
	return time.Now().UTC()
}

func (a MediaAuthority) check(ctx context.Context, q *sqlc.Queries) error {
	instance, err := q.InstanceID(ctx)
	if err != nil {
		return err
	}
	if instance != a.StoreID {
		return ErrMediaAuthority
	}
	if a.StoreID == uuid.Nil || a.SourceID == uuid.Nil || a.ReviewID < 1 {
		return ErrMediaAuthority
	}
	_, err = q.LockReviewMediaAuthority(ctx, sqlc.LockReviewMediaAuthorityParams{SourceID: a.SourceID, ReviewID: a.ReviewID, DraftBinding: a.draftBinding, DraftProduct: a.draftProduct})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrMediaAuthority
	}
	return err
}

// withBudget checks ownership before the potentially remote entitlement read.
// Repeat the authority check inside the transaction; the media usage row is
// the same lock used by mirror reservations and downgrade observations.
func (i MediaIssuer) withBudget(ctx context.Context, a MediaAuthority, fn func(*sqlc.Queries, int64, int64, time.Time) error) error {
	if i.DB == nil || i.Quota == nil || i.TxLimit == nil {
		return ErrMediaEntitlement
	}
	if err := a.check(ctx, sqlc.New(i.DB)); err != nil {
		return err
	}
	quota, err := i.Quota(ctx, a.StoreID)
	if err != nil {
		return err
	}
	if quota < 1 {
		return ErrMediaEntitlement
	}
	tx, err := i.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := sqlc.New(tx)
	if err = a.check(ctx, q); err != nil {
		return err
	}
	if err = q.EnsureReviewMediaUsage(ctx); err != nil {
		return err
	}
	used, err := q.LockReviewMediaUsage(ctx)
	if err != nil {
		return err
	}
	tierLimit, err := i.TxLimit(ctx, tx, a.StoreID)
	if err != nil {
		return err
	}
	if tierLimit < 1 {
		return ErrMediaEntitlement
	}
	active, err := q.ReviewMediaRetentionActive(ctx)
	if err != nil {
		return err
	}
	if !active {
		return ErrMediaEntitlement
	}
	if err = fn(q, min(quota, tierLimit), used, i.now().Truncate(time.Microsecond)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (i MediaIssuer) Issue(ctx context.Context, a MediaAuthority, r MediaUploadRequest) (MediaUploadGrant, error) {
	upload := model.MediaReservation{MediaScope: model.MediaScope{StoreID: a.StoreID, SourceID: a.SourceID, ReviewID: a.ReviewID, UploadID: uuid.New()}, Size: r.Length, MIME: r.ContentType}
	if a.StoreID == uuid.Nil || a.SourceID == uuid.Nil || a.ReviewID < 1 {
		return MediaUploadGrant{}, ErrMediaAuthority
	}
	if r.RequestID == uuid.Nil || len(r.SHA256) != sha256.Size*2 {
		return MediaUploadGrant{}, ErrMediaUpload
	}
	if _, err := hex.Decode(upload.SHA256[:], []byte(r.SHA256)); err != nil {
		return MediaUploadGrant{}, ErrMediaUpload
	}
	if _, err := upload.StagingKey(); err != nil {
		return MediaUploadGrant{}, err
	}
	var grant MediaUploadGrant
	err := i.withBudget(ctx, a, func(q *sqlc.Queries, quota, used int64, now time.Time) error {
		previous, err := q.FindReviewMediaRequest(ctx, r.RequestID)
		if err == nil {
			if previous.SourceID != a.SourceID || previous.ReviewID != a.ReviewID || previous.ContentType != r.ContentType || previous.BodyBytes != r.Length || !bytes.Equal(previous.SourceSha256, upload.SHA256[:]) {
				return ErrMediaConflict
			}
			switch previous.State {
			case "reserved":
				if !now.Before(previous.ExpiresAt) {
					return ErrMediaExpired
				}
				if used > quota {
					return ErrMediaQuota
				}
			case "queued", "validating", "ready":
			default:
				return ErrMediaExpired
			}
			upload.UploadID = previous.ID
			grant = MediaUploadGrant{ID: previous.ID, State: previous.State, ExpiresAt: previous.ExpiresAt}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if r.Length > quota-used {
			return ErrMediaQuota
		}
		slots, err := q.CountReviewMediaSlots(ctx, sqlc.CountReviewMediaSlotsParams{SourceID: a.SourceID, ReviewID: a.ReviewID})
		if err != nil {
			return err
		}
		if strings.HasPrefix(r.ContentType, "video/") && slots.Videos >= model.MaxReviewVideos || strings.HasPrefix(r.ContentType, "image/") && slots.Photos >= model.MaxReviewPhotos {
			return ErrMediaSlots
		}
		grant = MediaUploadGrant{ID: upload.UploadID, State: "reserved", ExpiresAt: now.Add(5 * time.Minute)}
		if !a.draftUntil.IsZero() && a.draftUntil.Before(grant.ExpiresAt) {
			if a.draftUntil.Sub(now) < time.Second {
				return ErrMediaExpired
			}
			grant.ExpiresAt = a.draftUntil
		}
		if err = q.CreateReviewMediaUpload(ctx, sqlc.CreateReviewMediaUploadParams{SourceID: a.SourceID, ReviewID: a.ReviewID, ID: grant.ID, RequestID: r.RequestID, ContentType: r.ContentType, BodyBytes: r.Length, SourceSha256: upload.SHA256[:], ReservedAt: now, ExpiresAt: grant.ExpiresAt}); err != nil {
			return err
		}
		return q.AdjustReviewMediaUsage(ctx, r.Length)
	})
	if err != nil {
		return MediaUploadGrant{}, err
	}
	if grant.State != "reserved" {
		return grant, nil
	}
	// Freeze signing time: even a delayed or retried request cannot move expiry.
	at := i.now()
	ttl := min(5*time.Minute, grant.ExpiresAt.Sub(at)).Truncate(time.Second)
	if ttl < time.Second {
		return MediaUploadGrant{}, ErrMediaExpired
	}
	stage := i.Stage
	stage.Now = func() time.Time { return at }
	key, err := upload.StagingKey()
	if err != nil {
		return MediaUploadGrant{}, err
	}
	grant.PutURL, err = stage.PresignPut(key, r.Length, r.ContentType, ttl)
	if err != nil {
		return MediaUploadGrant{}, err
	}
	grant.Headers = map[string]string{"Content-Length": strconv.FormatInt(r.Length, 10), "Content-Type": r.ContentType}
	return grant, nil
}

// Complete queues validation; the staging object is never a public receipt.
func (i MediaIssuer) Complete(ctx context.Context, a MediaAuthority, id uuid.UUID) (string, error) {
	var state string
	err := i.withBudget(ctx, a, func(q *sqlc.Queries, quota, used int64, now time.Time) error {
		if used > quota {
			return ErrMediaQuota
		}
		var err error
		state, err = q.QueueReviewMediaUpload(ctx, sqlc.QueueReviewMediaUploadParams{SourceID: a.SourceID, ReviewID: a.ReviewID, ID: id, NowAt: pgtype.Timestamptz{Time: now, Valid: true}})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMediaExpired
		}
		return err
	})
	if err != nil {
		return "", err
	}
	return state, nil
}

// stage sends the body to private staging with the server-issued, object-specific capability of a
// reserved grant. It is never redirected, and the staged object is not a public receipt.
func (i MediaIssuer) stage(ctx context.Context, grant MediaUploadGrant, mime string, body []byte) error {
	put, err := http.NewRequestWithContext(ctx, http.MethodPut, grant.PutURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	put.Header.Set("Content-Type", mime)
	client := http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if i.Stage.HTTP != nil {
		client.Transport = i.Stage.HTTP.Transport
	}
	res, err := client.Do(put)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode/100 != 2 {
		return errors.New("private staging PUT refused")
	}
	return nil
}
