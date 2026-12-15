package reviews

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

// BuyerIntake is the store's intake of a buyer's own review and its photos or video. The Storefront
// proves the purchase (a review link or the signed-in customer) and passes those facts on each call;
// the intake owns the review records, the media allowance and private staging. Nothing it stores is
// public: a review waits for moderation, and an attachment is validated first and shown only with an
// approved review.
type BuyerIntake interface {
	// Submit writes or rewrites the buyer's review of one purchased product.
	Submit(ctx context.Context, store uuid.UUID, purchase Purchase, review BuyerReview) (Review, error)
	// Upload stages one attachment for the review being written and answers once it is validated.
	Upload(ctx context.Context, store uuid.UUID, purchase Purchase, upload BuyerUpload) (Media, error)
	// Attachments lists validated media for review IDs taken from proved purchase rows.
	Attachments(ctx context.Context, store uuid.UUID, ids []int64) (map[int64][]Media, error)
	// Preview reads back one validated attachment of the buyer's own review.
	Preview(ctx context.Context, store uuid.UUID, purchase Purchase, product, media int64) (BuyerPreview, error)
}

type BuyerReview struct {
	ProductID int64
	Rating    int
	Text      string
	// Key makes a repeated submission answer the first result; Version is the review version the
	// buyer last read when rewriting.
	Key      string
	Version  string
	MediaIDs []int64
}

type BuyerUpload struct {
	ProductID int64
	// Key makes a repeated upload of the same file the same attachment.
	Key  string
	Name string
	MIME string
	Body []byte
}

type BuyerPreview struct {
	MIME string
	Body []byte
}

var (
	// ErrBuyerNotEligible: the purchase does not (or no longer) allow a review of this product.
	ErrBuyerNotEligible = errors.New("this purchase cannot review the product")
	// ErrBuyerInvalid: the review, attachment selection or upload request is malformed.
	ErrBuyerInvalid = errors.New("invalid review")
	// ErrBuyerConflict: the review changed, or attachments are added only while first writing it.
	ErrBuyerConflict = errors.New("the review changed")
	// ErrBuyerMediaLimit: the review already holds its photos or video, or the store's allowance is used up.
	ErrBuyerMediaLimit = errors.New("review attachment limit reached")
	// ErrBuyerMediaRejected: the file is not a photo or video the store accepts.
	ErrBuyerMediaRejected = errors.New("review attachment refused")
	// ErrBuyerMediaPending: the attachment is stored and still being checked; the same upload may be repeated.
	ErrBuyerMediaPending = errors.New("review attachment is still being checked")
	// ErrBuyerMediaUnavailable: the store keeps no review attachments (no private storage or allowance).
	ErrBuyerMediaUnavailable = errors.New("review attachments are unavailable")
	// ErrBuyerMediaNotFound: no validated attachment of this buyer's review has that ID.
	ErrBuyerMediaNotFound = errors.New("review attachment not found")
)
