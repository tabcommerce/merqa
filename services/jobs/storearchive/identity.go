package storearchive

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
)

// ReplaceStoreIdentity changes native bindings and retires grants in the caller's transaction.
// Each foreign-key family changes together so immediate constraints see its new parent and children.
func ReplaceStoreIdentity(ctx context.Context, tx pgx.Tx, old, id uuid.UUID) error {
	q := exitrestore.New(tx)
	if err := q.RebindArchiveMedia(ctx, exitrestore.RebindArchiveMediaParams{OldID: old, NewID: id}); err != nil {
		return err
	}
	if err := q.RebindArchivePaymentSources(ctx, exitrestore.RebindArchivePaymentSourcesParams{OldID: old, NewID: id}); err != nil {
		return err
	}
	if err := q.RebindArchiveReviewSources(ctx, exitrestore.RebindArchiveReviewSourcesParams{OldID: old, NewID: id}); err != nil {
		return err
	}
	if err := q.RebindArchiveRedirectSources(ctx, exitrestore.RebindArchiveRedirectSourcesParams{OldID: old, NewID: id}); err != nil {
		return err
	}
	if err := q.RebindArchiveAccountSources(ctx, exitrestore.RebindArchiveAccountSourcesParams{OldID: old, NewID: id}); err != nil {
		return err
	}
	if err := q.RebindArchiveNativeSources(ctx, exitrestore.RebindArchiveNativeSourcesParams{OldID: old, NewID: id}); err != nil {
		return err
	}
	if err := q.RetireArchiveAuthorizations(ctx); err != nil {
		return err
	}
	if err := q.CancelArchiveDeliveries(ctx); err != nil {
		return err
	}
	return q.ReplaceArchiveIdentity(ctx, id)
}
