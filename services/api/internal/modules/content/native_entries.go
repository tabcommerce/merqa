package content

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// slugTaken: content_entries_slug_key refused the write. A page or a blog owns its handle, an article owns
// it within its blog; the index decides, so two saves racing for one handle cannot both win.
func slugTaken(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "content_entries_slug_key"
}

func entryRevision(ctx context.Context, q *sqlc.Queries, store uuid.UUID, kind string, id int64, expected string) (int64, error) {
	rev, err := q.LockContentEntry(ctx, sqlc.LockContentEntryParams{Kind: kind, EntryID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, &adminerr.Error{Status: 404, Message: "Content entry not found."}
	}
	if err != nil {
		return 0, err
	}
	if strconv.FormatInt(rev, 10) != expected {
		return 0, &adminerr.ConflictError{}
	}
	return rev, nil
}

func validateEntry(in *ContentInput) error {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || !slices.Contains([]string{"draft", "publish", "private", "pending"}, in.Status) {
		return &adminerr.Error{Status: 422, Message: "Enter a title and a valid publication status."}
	}
	return nil
}

func (s *Service) saveEntry(ctx context.Context, a audit.Actor, kind string, id int64, version, key string, in ContentInput) (ContentEntry, error) {
	var out ContentEntry
	create := id == 0
	action := "update"
	if create {
		action = "create"
	}
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		receipt := command.Receipt{Store: a.StoreID, Operation: "admin." + kind + ".create", Key: key}
		var rev int64
		if create {
			replay, err := receipt.Claim(ctx, q, in, &out)
			if err != nil || replay {
				return err
			}
		}
		// Keep cover selection and file alt edits in the same lock order as catalog writes.
		if in.ImageID > 0 {
			if err := q.LockNativeCatalogWrites(ctx); err != nil {
				return err
			}
		}
		if !create {
			var err error
			rev, err = entryRevision(ctx, q, a.StoreID, kind, id, version)
			if err != nil {
				return err
			}
		}
		if err := validateEntry(&in); err != nil {
			return err
		}
		if in.Slug == "" {
			in.Slug = in.Title
		}
		in.Slug = handle(in.Slug)
		if in.BlogID != nil && *in.BlogID > 0 {
			exists, err := q.HasContentBlog(ctx, *in.BlogID)
			if err != nil {
				return err
			}
			if kind != "article" || !exists {
				return &adminerr.Error{Status: 422, Message: "Choose an existing blog for this article."}
			}
		}
		var image []byte
		if in.ImageID > 0 {
			var err error
			image, err = q.GetMediaImage(ctx, in.ImageID)
			if errors.Is(err, pgx.ErrNoRows) {
				return &adminerr.Error{Status: 422, Message: "Choose an image from the media library."}
			}
			if err != nil {
				return err
			}
		}
		var err error
		in.Content, err = CleanRichHTML(in.Content)
		if err != nil {
			return err
		}
		in.Excerpt, err = CleanRichHTML(in.Excerpt)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		if create {
			id, err = q.CreateContentEntry(ctx, sqlc.CreateContentEntryParams{Kind: kind, Image: image, Entry: raw})
		} else {
			_, err = q.UpdateContentEntry(ctx, sqlc.UpdateContentEntryParams{Kind: kind, Image: image, Entry: raw, EntryID: id, ExpectedVersion: rev})
		}
		if slugTaken(err) {
			return &adminerr.Error{Status: 422, Code: "slug_taken", Message: "Another " + kind + " already uses this URL handle. Choose a different one."}
		}
		if err != nil {
			return err
		}
		result, err := readEntries(ctx, q, sqlc.ReadContentEntriesParams{Kind: kind, EntryID: id, PageSize: 1})
		if err != nil {
			return err
		}
		out = result.Items[0]
		if create {
			return receipt.Finish(ctx, q, id, 1, out)
		}
		return nil
	})
	s.deps.Audit.Record(ctx, a, audit.Write{Action: kind + "s." + action, ResourceType: kind + "s", ResourceID: adminerr.ID(id), After: summary(out)}, err)
	if err != nil {
		return ContentEntry{}, err
	}
	return out, nil
}
func (s *Service) deleteEntry(ctx context.Context, a audit.Actor, kind string, id int64, expected string) error {
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		rev, err := entryRevision(ctx, q, a.StoreID, kind, id, expected)
		if err != nil {
			return err
		}
		if kind == "blog" {
			articles, err := q.HasBlogArticles(ctx, id)
			if err != nil {
				return err
			}
			if articles {
				return &adminerr.Error{Status: 422, Message: "Move the blog's articles before deleting it."}
			}
		}
		_, err = q.DeleteContentEntry(ctx, sqlc.DeleteContentEntryParams{Kind: kind, EntryID: id, ExpectedVersion: rev})
		return err
	})
	s.deps.Audit.Record(ctx, a, audit.Write{Action: kind + "s.delete", ResourceType: kind + "s", ResourceID: adminerr.ID(id)}, err)
	return err
}
