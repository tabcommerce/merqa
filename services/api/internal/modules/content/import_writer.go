package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var ErrImportSlugTaken = errors.New("content slug already exists")

func ImportEntry(ctx context.Context, tx pgx.Tx, kind string, target int64, in ContentInput) (int64, error) {
	if in.Title == "" || in.Slug == "" {
		return 0, errors.New("source content requires a title and slug")
	}
	var err error
	if in.Content, err = CleanRichHTML(in.Content); err != nil {
		return 0, err
	}
	if in.Excerpt, err = CleanRichHTML(in.Excerpt); err != nil {
		return 0, err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	q := sqlc.New(tx)
	var blog int64
	if in.BlogID != nil {
		blog = *in.BlogID
	}
	taken, err := q.OtherContentSlugExists(ctx, sqlc.OtherContentSlugExistsParams{Kind: kind, Slug: in.Slug, TargetID: target, Blog: blog})
	if err != nil {
		return 0, err
	}
	if taken {
		return 0, fmt.Errorf("%w: %s", ErrImportSlugTaken, in.Slug)
	}
	// The check above reads a snapshot; an admin save can take the handle before this write commits. The
	// savepoint keeps the import's transaction usable when the unique index then refuses the row.
	err = pgx.BeginFunc(ctx, tx, func(child pgx.Tx) error {
		q := sqlc.New(child)
		if target == 0 {
			target, err = q.CreateContentEntry(ctx, sqlc.CreateContentEntryParams{Kind: kind, Entry: raw})
			return err
		}
		rev, err := q.LockContentEntry(ctx, sqlc.LockContentEntryParams{Kind: kind, EntryID: target})
		if err != nil {
			return err
		}
		n, err := q.UpdateContentEntry(ctx, sqlc.UpdateContentEntryParams{Kind: kind, Entry: raw, EntryID: target, ExpectedVersion: rev})
		if err == nil && n != 1 {
			return pgx.ErrNoRows
		}
		return err
	})
	if slugTaken(err) {
		return 0, fmt.Errorf("%w: %s", ErrImportSlugTaken, in.Slug)
	}
	if err != nil {
		return 0, err
	}
	return target, nil
}
