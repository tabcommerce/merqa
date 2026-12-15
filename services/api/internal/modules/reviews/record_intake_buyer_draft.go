package reviews

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type BuyerDraftGrant struct {
	MediaUploadGrant
	ReviewID int64 `json:"review_id"`
	MediaID  int64 `json:"media_id"`
}

// IssueBuyerDraft and CompleteBuyerDraft take fresh purchase facts on each call;
// never accept a draft root or purchase binding from upload JSON.
func (i MediaIssuer) IssueBuyerDraft(ctx context.Context, scope RecordScope, facts BuyerPurchase, product int64, in MediaUploadRequest) (BuyerDraftGrant, error) {
	a, err := i.buyerDraftAuthority(ctx, scope, facts, product, true)
	if err != nil {
		return BuyerDraftGrant{}, err
	}
	g, err := i.Issue(ctx, a, in)
	if err != nil {
		return BuyerDraftGrant{}, err
	}
	id, err := sqlc.New(i.DB).FindDraftAttachmentID(ctx, sqlc.FindDraftAttachmentIDParams{SourceID: scope.Source, ReviewID: a.ReviewID, ID: g.ID})
	if err != nil {
		return BuyerDraftGrant{}, err
	}
	return BuyerDraftGrant{MediaUploadGrant: g, ReviewID: a.ReviewID, MediaID: id}, nil
}

func (i MediaIssuer) CompleteBuyerDraft(ctx context.Context, scope RecordScope, facts BuyerPurchase, product int64, id uuid.UUID) (string, error) {
	a, err := i.buyerDraftAuthority(ctx, scope, facts, product, false)
	if err != nil {
		return "", err
	}
	return i.Complete(ctx, a, id)
}

func (i MediaIssuer) buyerDraftAuthority(ctx context.Context, scope RecordScope, facts BuyerPurchase, product int64, create bool) (MediaAuthority, error) {
	if !facts.permits(scope, product) || product <= 0 {
		return MediaAuthority{}, ErrNotEligible
	}
	if i.DB == nil {
		return MediaAuthority{}, ErrMediaAuthority
	}
	b := facts.Purchase.Binding
	a := MediaAuthority{StoreID: scope.Store, SourceID: scope.Source, draftBinding: b, draftProduct: product}
	err := pgx.BeginFunc(ctx, i.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if create {
			if err := q.ReleaseExpiredBuyerBinding(ctx, sqlc.ReleaseExpiredBuyerBindingParams{SourceID: scope.Source, ProductID: product, Binding: b}); err != nil {
				return err
			}
			if err := q.TryCreateBuyerDraft(ctx, sqlc.TryCreateBuyerDraftParams{SourceID: scope.Source, ProductID: product, Binding: b}); err != nil {
				return err
			}
		}
		root, err := q.FindBuyerDraft(ctx, sqlc.FindBuyerDraftParams{SourceID: scope.Source, ProductID: product, Binding: b})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		a.ReviewID, a.draftUntil = root.ID, root.DraftExpiresAt.Time
		return err
	})
	return a, err
}

// SubmittedBuyerProducts lets the purchase-facts adapter count submitted items,
// including ones awaiting moderation, without treating a draft as a submission.
func (s RecordStore) SubmittedBuyerProducts(ctx context.Context, scope RecordScope, binding string, products []int64) ([]int64, error) {
	return sqlc.New(s.DB).SubmittedBuyerProducts(ctx, sqlc.SubmittedBuyerProductsParams{SourceID: scope.Source, Binding: binding, Products: products})
}

// RevokeBuyerDraft is a trusted refund/revocation hook. The original draft ID
// fences delayed events. Clearing its unique binding immediately permits a new
// eligible submission; persistent Jobs cleanup keeps the old object identities.
func (s RecordStore) RevokeBuyerDraft(ctx context.Context, scope RecordScope, product, draftID int64, binding string) error {
	return sqlc.New(s.DB).RevokeBuyerDraft(ctx, sqlc.RevokeBuyerDraftParams{SourceID: scope.Source, ProductID: product, ReviewID: draftID, Binding: binding})
}

func submitDraftAttachments(ctx context.Context, q *sqlc.Queries, scope RecordScope, id int64, selected []int64) error {
	// The root lock precedes the shared media ledger lock, just like upload
	// validation. Pending uploads not selected are fenced, not allowed to attach later.
	if _, err := q.LockReviewMediaUsage(ctx); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if len(selected) > 0 {
		matched, err := q.MatchBuyerDraftAttachments(ctx, sqlc.MatchBuyerDraftAttachmentsParams{SourceID: scope.Source, ReviewID: id, Selected: selected})
		if err != nil {
			return err
		}
		if len(matched) != len(selected) {
			return ErrInvalidIntake
		}
	}
	delta, err := q.CancelUnselectedDraftAttachments(ctx, sqlc.CancelUnselectedDraftAttachmentsParams{SourceID: scope.Source, ReviewID: id, Selected: selected})
	if err != nil || delta == 0 {
		return err
	}
	return q.AdjustReviewMediaUsage(ctx, -delta)
}
