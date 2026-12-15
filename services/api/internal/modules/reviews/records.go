package reviews

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/assetstore"
)

// RecordScope names the store whose reviews a request reads or writes. The store's own reviews use
// the instance identity as their source (NativeScope).
type RecordScope struct{ Store, Source uuid.UUID }

// NativeScope is the scope of the store's own review records.
func NativeScope(store uuid.UUID) RecordScope { return RecordScope{Store: store, Source: store} }

type RecordStore struct{ DB *pgxpool.Pool }

var moderationKey = regexp.MustCompile(`^[A-Za-z0-9_-]{16,100}$`)
var ErrModeration = errors.New("invalid review moderation request")
var ErrReviewNotFound = errors.New("review, reply or attachment not found")

// BuyerMedia accepts the binding from a verified purchase, never from the request body.
func (s RecordStore) BuyerMedia(ctx context.Context, scope RecordScope, reviewID, mediaID int64, binding string, private assetstore.R2) (Preview, error) {
	if binding == "" || reviewID <= 0 {
		return Preview{}, ErrMediaAuthority
	}
	return s.preview(ctx, scope.Store, sqlc.ReadPrivateReviewMediaParams{SourceID: scope.Source, ReviewID: reviewID, MediaID: mediaID, Binding: binding}, private)
}

func (s RecordStore) preview(ctx context.Context, store uuid.UUID, p sqlc.ReadPrivateReviewMediaParams, private assetstore.R2) (Preview, error) {
	q := sqlc.New(s.DB)
	r, err := q.ReadPrivateReviewMedia(ctx, p)
	if err != nil {
		return Preview{}, err
	}
	if len(r.ActualSha256) != sha256.Size || r.ActualBytes < 1 || r.ActualBytes > model.MediaByteLimit(r.ContentType) {
		return Preview{}, model.ErrInvalidMedia
	}
	scope := model.MediaScope{StoreID: store, SourceID: r.SourceID, ReviewID: r.ReviewID, UploadID: r.ID}
	sum := [sha256.Size]byte(r.ActualSha256)
	key, err := scope.ValidatedKey(sum)
	if err != nil {
		return Preview{}, err
	}
	reader, size, err := private.Open(ctx, key)
	if err != nil {
		return Preview{}, err
	}
	defer reader.Close()
	if size >= 0 && size != r.ActualBytes {
		return Preview{}, model.ErrInvalidMedia
	}
	body, err := io.ReadAll(io.LimitReader(reader, r.ActualBytes+1))
	if err != nil {
		return Preview{}, err
	}
	if int64(len(body)) != r.ActualBytes || sha256.Sum256(body) != sum {
		return Preview{}, model.ErrInvalidMedia
	}
	current, err := q.ReadPrivateReviewMedia(ctx, p)
	if err != nil {
		return Preview{}, err
	}
	if current.SourceID != r.SourceID || current.ID != r.ID || current.ReviewID != r.ReviewID || current.ContentType != r.ContentType || current.ActualBytes != r.ActualBytes || !bytes.Equal(current.ActualSha256, r.ActualSha256) {
		return Preview{}, ErrMediaAuthority
	}
	return Preview{MIME: r.ContentType, Bytes: base64.StdEncoding.EncodeToString(body)}, nil
}

func (s RecordStore) List(ctx context.Context, scope RecordScope, f Filter) (model.List, error) {
	return recordList(ctx, sqlc.New(s.DB), scope, f)
}

func recordList(ctx context.Context, q *sqlc.Queries, scope RecordScope, f Filter) (model.List, error) {
	if scope.Store == uuid.Nil || scope.Source == uuid.Nil || f.Rating < 0 || f.Rating > 5 || f.Page < 0 || f.Page > 10000 || f.PerPage < 0 || f.PerPage > 100 {
		return model.List{}, ErrModeration
	}
	page, size := max(1, f.Page), f.PerPage
	if size == 0 {
		size = 25
	}
	switch f.Status {
	case "":
		f.Status = "all"
	case "approve":
		f.Status = "approved"
	case "hold":
		f.Status = "unapproved"
	}
	out := model.List{Page: page, Items: []model.Review{}}
	r, err := q.ReviewAdminPage(ctx, sqlc.ReviewAdminPageParams{SourceID: scope.Source, ProductID: f.ProductID, ReviewID: f.ReviewID, Search: strings.TrimSpace(f.Search), IncludeAllStatuses: f.IncludeAllStatuses, StatusFilter: f.Status, Stars: int16(f.Rating), MediaOnly: f.MediaOnly, StartAt: int32((page - 1) * size), PageSize: int32(size)})
	if err != nil {
		return out, err
	}
	out.Total = int(r.Total)
	out.Pages = (out.Total + size - 1) / size
	out.Average = r.Average
	out.RatingCounts = map[string]int{}
	if f.ProductID > 0 {
		out.RatingCounts = map[string]int{"1": 0, "2": 0, "3": 0, "4": 0, "5": 0}
	}
	if err = json.Unmarshal(r.RatingCounts, &out.RatingCounts); err != nil {
		return out, err
	}
	err = json.Unmarshal(r.Items, &out.Items)
	return out, err
}

func (s RecordStore) Moderate(ctx context.Context, scope RecordScope, in Moderation) (model.Review, error) {
	var out model.Review
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		out, err = moderateRecord(ctx, sqlc.New(tx), scope, in, "")
		return err
	})
	if err != nil {
		return model.Review{}, err
	}
	return out, nil
}

func moderateRecord(ctx context.Context, q *sqlc.Queries, scope RecordScope, in Moderation, versionPrefix string) (model.Review, error) {
	var out model.Review
	if scope.Store == uuid.Nil || scope.Source == uuid.Nil || in.ID < 1 || !moderationKey.MatchString(in.Key) {
		return out, ErrModeration
	}
	needsReply := in.Action == "edit_reply" || in.Action == "delete_reply"
	if in.ReplyID < 0 || in.MediaID < 0 || needsReply != (in.ReplyID > 0) || (in.Action == "remove_media") != (in.MediaID > 0) {
		return out, ErrModeration
	}
	needsText := in.Action == "reply" || in.Action == "edit_reply"
	if needsText != (in.Text != "") || needsText && (!validReviewString(in.Text, 1, 5000) || strings.TrimSpace(in.Text) == "") {
		return out, ErrModeration
	}
	request, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	hash := sha256.Sum256(request)
	root, err := q.LockReviewRoot(ctx, sqlc.LockReviewRootParams{SourceID: scope.Source, ID: in.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrReviewNotFound
	}
	if err != nil {
		return out, err
	}
	receipt, err := q.ReadReviewReceipt(ctx, sqlc.ReadReviewReceiptParams{SourceID: scope.Source, ReviewID: in.ID, OperationKey: in.Key})
	if err == nil {
		if !bytes.Equal(hash[:], receipt.Fingerprint) {
			return out, ErrConflict
		}
		err = json.Unmarshal(receipt.Result, &out)
		return out, err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if versionPrefix+strconv.FormatInt(root.Version, 10) != in.Version {
		return out, ErrConflict
	}
	status := root.Status
	switch in.Action {
	case "approve":
		status = "approved"
		if err = q.ApproveReadyReviewMedia(ctx, sqlc.ApproveReadyReviewMediaParams{SourceID: scope.Source, ReviewID: in.ID, ApprovedVersion: root.Version + 1}); err != nil {
			return out, err
		}
	case "remove_media":
		if _, err = q.LockReviewMediaUsage(ctx); errors.Is(err, pgx.ErrNoRows) {
			return out, ErrReviewNotFound
		} else if err != nil {
			return out, err
		}
		size, err := q.DetachReadyReviewMedia(ctx, sqlc.DetachReadyReviewMediaParams{SourceID: scope.Source, ReviewID: in.ID, MediaID: in.MediaID})
		if errors.Is(err, pgx.ErrNoRows) {
			return out, ErrReviewNotFound
		}
		if err != nil {
			return out, err
		}
		if err = q.AdjustReviewMediaUsage(ctx, -size); err != nil {
			return out, err
		}
	case "hold":
		status = "unapproved"
	case "spam", "trash":
		status = in.Action
	case "reply", "edit_reply", "delete_reply":
		if in.Action == "reply" {
			_, err = q.CreateMerchantReply(ctx, sqlc.CreateMerchantReplyParams{SourceID: scope.Source, ProductID: root.ProductID, ParentID: pgtype.Int8{Int64: in.ID, Valid: true}, Body: in.Text})
		} else {
			var n int64
			n, err = q.ChangeMerchantReply(ctx, sqlc.ChangeMerchantReplyParams{SourceID: scope.Source, ParentID: in.ID, ReplyID: in.ReplyID, Body: in.Text, Deleting: in.Action == "delete_reply"})
			if err == nil && n != 1 {
				return out, ErrReviewNotFound
			}
		}
		if err != nil {
			return out, err
		}
	default:
		return out, ErrModeration
	}
	if err = q.ModerateReviewRoot(ctx, sqlc.ModerateReviewRootParams{SourceID: scope.Source, ID: in.ID, Status: status}); err != nil {
		return out, err
	}
	list, err := recordList(ctx, q, scope, Filter{ReviewID: in.ID})
	if err != nil {
		return out, err
	}
	if len(list.Items) != 1 {
		return out, pgx.ErrNoRows
	}
	out = list.Items[0]
	out.Version = versionPrefix + out.Version
	result, err := json.Marshal(out)
	if err != nil {
		return model.Review{}, err
	}
	if err = q.SaveReviewReceipt(ctx, sqlc.SaveReviewReceiptParams{SourceID: scope.Source, ReviewID: in.ID, OperationKey: in.Key, Fingerprint: hash[:], Result: result}); err != nil {
		return model.Review{}, err
	}
	return out, nil
}
