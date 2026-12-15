package reviews

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/assetstore"
)

// BuyerIntake serves the Storefront's buyer reviews from the store's own records
// (model.BuyerIntake). The caller has proved the purchase; every call rechecks it against the
// product and never takes a draft, review or binding from the browser.
type BuyerIntake struct {
	DB *pgxpool.Pool
	// Media issues private staging uploads; nil: the store keeps no review attachments.
	Media *MediaIssuer
	// Private reads validated attachments back for the buyer's own preview.
	Private assetstore.R2
	// Wait bounds how long an upload waits for Jobs to validate it (default 30 seconds).
	Wait time.Duration
}

var _ model.BuyerIntake = BuyerIntake{}

var buyerUploadNamespace = uuid.NewSHA1(uuid.NameSpaceURL, []byte("merqa/review-buyer-upload/v1"))

func buyerFacts(store uuid.UUID, p model.Purchase) (RecordScope, BuyerPurchase) {
	scope := NativeScope(store)
	return scope, BuyerPurchase{Scope: scope, Purchase: p}
}

func (b BuyerIntake) Submit(ctx context.Context, store uuid.UUID, p model.Purchase, in model.BuyerReview) (model.Review, error) {
	scope, facts := buyerFacts(store, p)
	if in.Key == "" {
		in.Key = strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	out, err := (RecordStore{b.DB}).SubmitBuyer(ctx, scope, facts, BuyerSubmission{ProductID: in.ProductID, Rating: in.Rating, Text: in.Text, Key: in.Key, Version: in.Version, MediaIDs: in.MediaIDs})
	return out, buyerError(err)
}

func (b BuyerIntake) Upload(ctx context.Context, store uuid.UUID, p model.Purchase, in model.BuyerUpload) (model.Media, error) {
	if b.Media == nil || b.DB == nil {
		return model.Media{}, model.ErrBuyerMediaUnavailable
	}
	if limit := model.MediaByteLimit(in.MIME); limit == 0 || len(in.Body) < 1 || int64(len(in.Body)) > limit || len(in.Key) > 100 {
		return model.Media{}, model.ErrBuyerMediaRejected
	}
	scope, facts := buyerFacts(store, p)
	digest := sha256.Sum256(in.Body)
	// The same file sent again for the same purchase and product (a retry, or a second wait for
	// validation) is the same attachment, with or without a client key.
	name := strings.Join([]string{store.String(), p.Binding, strconv.FormatInt(in.ProductID, 10), uuid.NewSHA1(uuid.Nil, []byte(in.Key)).String(), hex.EncodeToString(digest[:])}, "\n")
	request := MediaUploadRequest{RequestID: uuid.NewSHA1(buyerUploadNamespace, []byte(name)), ContentType: in.MIME, Length: int64(len(in.Body)), SHA256: hex.EncodeToString(digest[:])}
	grant, err := b.Media.IssueBuyerDraft(ctx, scope, facts, in.ProductID, request)
	if err != nil {
		return model.Media{}, buyerError(err)
	}
	if grant.State == "reserved" {
		if err = b.Media.stage(ctx, grant.MediaUploadGrant, in.MIME, in.Body); err != nil {
			return model.Media{}, err
		}
		if _, err = b.Media.CompleteBuyerDraft(ctx, scope, facts, in.ProductID, grant.ID); err != nil {
			return model.Media{}, buyerError(err)
		}
	}
	// Jobs decodes and re-encodes the staged object; only then is it an attachment a review can keep.
	wait := b.Wait
	if wait <= 0 {
		wait = 30 * time.Second
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		row, err := sqlc.New(b.DB).FindReviewMediaRequest(ctx, request.RequestID)
		if err != nil {
			return model.Media{}, err
		}
		switch row.State {
		case "ready":
			return model.Media{ID: grant.MediaID, MIME: in.MIME, Name: in.Name, Size: int64(len(in.Body))}, nil
		case "reserved", "queued", "validating":
		default:
			return model.Media{}, model.ErrBuyerMediaRejected
		}
		select {
		case <-ctx.Done():
			return model.Media{}, ctx.Err()
		case <-deadline.C:
			return model.Media{}, model.ErrBuyerMediaPending
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (b BuyerIntake) Attachments(ctx context.Context, store uuid.UUID, ids []int64) (map[int64][]model.Media, error) {
	rows, err := sqlc.New(b.DB).ListBuyerReviewAttachments(ctx, sqlc.ListBuyerReviewAttachmentsParams{ReviewIds: ids})
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]model.Media)
	for _, row := range rows {
		out[row.ReviewID] = append(out[row.ReviewID], model.Media{ID: row.MediaID, MIME: row.ContentType, Size: row.ActualBytes})
	}
	return out, nil
}

func (b BuyerIntake) Preview(ctx context.Context, store uuid.UUID, p model.Purchase, product, media int64) (model.BuyerPreview, error) {
	scope, facts := buyerFacts(store, p)
	if !facts.permits(scope, product) || media < 1 {
		return model.BuyerPreview{}, model.ErrBuyerNotEligible
	}
	review, err := sqlc.New(b.DB).FindBuyerReviewRoot(ctx, sqlc.FindBuyerReviewRootParams{SourceID: scope.Source, ProductID: product, Binding: p.Binding})
	if errors.Is(err, pgx.ErrNoRows) {
		return model.BuyerPreview{}, model.ErrBuyerMediaNotFound
	}
	if err != nil {
		return model.BuyerPreview{}, err
	}
	out, err := (RecordStore{b.DB}).preview(ctx, scope.Store, sqlc.ReadPrivateReviewMediaParams{SourceID: scope.Source, MediaID: media, Binding: p.Binding, ReviewID: review}, b.Private)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrMediaAuthority) {
		return model.BuyerPreview{}, model.ErrBuyerMediaNotFound
	}
	if err != nil {
		return model.BuyerPreview{}, err
	}
	body, err := base64.StdEncoding.DecodeString(out.Bytes)
	return model.BuyerPreview{MIME: out.MIME, Body: body}, err
}

// buyerError names the outcomes the Storefront tells a buyer about; anything else stays an
// internal failure.
func buyerError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotEligible), errors.Is(err, ErrMediaAuthority):
		return model.ErrBuyerNotEligible
	case errors.Is(err, ErrInvalidIntake), errors.Is(err, ErrMediaUpload), errors.Is(err, model.ErrInvalidMedia):
		return model.ErrBuyerInvalid
	case errors.Is(err, ErrConflict), errors.Is(err, ErrMediaConflict), errors.Is(err, ErrMediaExpired):
		return model.ErrBuyerConflict
	case errors.Is(err, ErrMediaSlots), errors.Is(err, ErrMediaQuota):
		return model.ErrBuyerMediaLimit
	case errors.Is(err, ErrMediaEntitlement):
		return model.ErrBuyerMediaUnavailable
	}
	return err
}
