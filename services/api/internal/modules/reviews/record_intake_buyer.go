package reviews

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	model "tabcommerce.io/domain/reviews"
)

// BuyerPurchase is supplied only by the trusted purchase-facts adapter (J), after checking the
// current shopper session/link and the store's current source. Binding is stable for a purchase,
// not the session token. ReviewsAllowed includes the store and product review switches.
type BuyerPurchase struct {
	Scope    RecordScope    `json:"-"`
	Purchase model.Purchase `json:"-"`
}

func (f BuyerPurchase) permits(scope RecordScope, product int64) bool {
	p := f.Purchase
	if scope != f.Scope || scope.Store == uuid.Nil || scope.Source == uuid.Nil || p.Status != "completed" || p.OrderID < 1 || strings.TrimSpace(p.Binding) == "" || !validReviewString(p.Binding, 1, 256) {
		return false
	}
	for _, item := range p.Items {
		if item.ProductID == product && item.Published && item.ReviewsAllowed && item.Quantity > 0 {
			return true
		}
	}
	return false
}

type BuyerSubmission struct {
	ProductID int64   `json:"product_id"`
	Rating    int     `json:"rating"`
	Text      string  `json:"text"`
	Key       string  `json:"idempotency_key"`
	Version   string  `json:"expected_version,omitempty"`
	MediaIDs  []int64 `json:"media_ids"`
}

func (s RecordStore) SubmitBuyer(ctx context.Context, scope RecordScope, facts BuyerPurchase, in BuyerSubmission) (model.Review, error) {
	var out model.Review
	in.Text = strings.TrimSpace(in.Text)
	if s.DB == nil || in.ProductID < 1 || in.Rating < 1 || in.Rating > 5 || !validReviewString(in.Text, 1, 5000) || !moderationKey.MatchString(in.Key) || len(in.Version) > 64 || len(in.MediaIDs) > 6 {
		return out, ErrInvalidIntake
	}
	if !facts.permits(scope, in.ProductID) {
		return out, ErrNotEligible
	}
	if in.MediaIDs == nil {
		in.MediaIDs = []int64{}
	}
	data, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	hash := sha256.Sum256(data)
	// A buyer cannot consume a merchant receipt, including if both use the same key string.
	key := "buyer:" + in.Key
	p := facts.Purchase
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	q := sqlc.New(tx)
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = "Customer"
	}
	var created int64
	if in.Version == "" {
		if err = q.ReleaseExpiredBuyerBinding(ctx, sqlc.ReleaseExpiredBuyerBindingParams{SourceID: scope.Source, ProductID: in.ProductID, Binding: p.Binding}); err != nil {
			return out, err
		}
		created, err = q.TryCreateBuyerReview(ctx, sqlc.TryCreateBuyerReviewParams{SourceID: scope.Source, ProductID: in.ProductID, Binding: p.Binding, Author: name, AuthorEmail: p.Email, Rating: int16(in.Rating), Body: in.Text})
		if err != nil {
			return out, err
		}
	}
	root, err := q.LockBuyerReview(ctx, sqlc.LockBuyerReviewParams{SourceID: scope.Source, ProductID: in.ProductID, Binding: p.Binding})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrConflict
	}
	if err != nil {
		return out, err
	}
	if root.Status == "trash" || root.Status == "spam" {
		return out, ErrNotEligible
	}
	receipt, err := q.ReadReviewReceipt(ctx, sqlc.ReadReviewReceiptParams{SourceID: scope.Source, ReviewID: root.ID, OperationKey: key})
	switch {
	case err == nil:
		if !bytes.Equal(receipt.Fingerprint, hash[:]) {
			return out, ErrConflict
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return out, err
	default:
		if root.Draft {
			if in.Version != "" {
				return out, ErrConflict
			}
			if err = submitDraftAttachments(ctx, q, scope, root.ID, in.MediaIDs); err != nil {
				return out, err
			}
			n, err := q.ConvertBuyerDraft(ctx, sqlc.ConvertBuyerDraftParams{SourceID: scope.Source, ProductID: in.ProductID, ID: root.ID, Binding: p.Binding, Rating: int16(in.Rating), Body: in.Text, Author: name, AuthorEmail: p.Email})
			if err != nil {
				return out, err
			}
			if n != 1 {
				return out, ErrConflict
			}
		} else {
			if created == 0 && in.Version != strconv.FormatInt(root.Version, 10) {
				return out, ErrConflict
			}
			if err = replaceBuyerAttachments(ctx, q, scope, root.ID, in.MediaIDs); err != nil {
				return out, err
			}
		}
		if !root.Draft && created == 0 {
			n, err := q.EditBuyerReview(ctx, sqlc.EditBuyerReviewParams{SourceID: scope.Source, ID: root.ID, Version: root.Version, Binding: p.Binding, Rating: int16(in.Rating), Body: in.Text})
			if err != nil {
				return out, err
			}
			if n != 1 {
				return out, ErrConflict
			}
		}
		// No second copy of purchase facts or of the buyer's content in the receipt.
		err = q.SaveReviewReceipt(ctx, sqlc.SaveReviewReceiptParams{SourceID: scope.Source, ReviewID: root.ID, OperationKey: key, Fingerprint: hash[:], Result: []byte(`{}`)})
		if err != nil {
			return out, err
		}
	}
	list, err := recordList(ctx, q, scope, Filter{ReviewID: root.ID})
	if err != nil {
		return out, err
	}
	if len(list.Items) != 1 {
		return out, pgx.ErrNoRows
	}
	if err = tx.Commit(ctx); err != nil {
		return out, err
	}
	out = list.Items[0]
	out.Customer, out.Status = false, ""
	return out, nil
}

// The root is locked before checking media, as in worker validation and merchant removal.
// IDs may only retain this root's validated uploads; a new or foreign attachment cannot be
// adopted by guessing an ID. Omitted ready media leaves the budget and goes to normal GC.
func replaceBuyerAttachments(ctx context.Context, q *sqlc.Queries, scope RecordScope, id int64, selected []int64) error {
	m, err := q.BuyerReviewAttachments(ctx, sqlc.BuyerReviewAttachmentsParams{SourceID: scope.Source, ReviewID: id, Selected: selected})
	if err != nil {
		return err
	}
	if m.Pending != 0 {
		return ErrConflict
	}
	if m.Matched != int64(len(selected)) {
		return ErrInvalidIntake
	}
	if m.Ready == 0 {
		return nil
	}
	if _, err = q.LockReviewMediaUsage(ctx); err != nil {
		return err
	}
	n, err := q.ReplaceBuyerReviewAttachments(ctx, sqlc.ReplaceBuyerReviewAttachmentsParams{SourceID: scope.Source, ReviewID: id, Selected: selected})
	if err != nil || n == 0 {
		return err
	}
	return q.AdjustReviewMediaUsage(ctx, -n)
}
