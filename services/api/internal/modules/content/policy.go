package content

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/themeproto/settings"
)

// WritePolicyPage participates in the caller's settings transaction. On an
// existing page the policy editor owns the title, body and publication state
// only. In particular, never regenerate a handle from an imported title.
func WritePolicyPage(ctx context.Context, q *sqlc.Queries, store uuid.UUID, id int64, version string, in ContentInput) (ContentEntry, error) {
	if err := validateEntry(&in); err != nil {
		return ContentEntry{}, err
	}
	body, err := CleanRichHTML(in.Content)
	if err != nil {
		return ContentEntry{}, err
	}
	if id == 0 {
		slug := handle(in.Slug)
		if slug == "" || settings.SanitizeCheckoutPolicyHTML(body) == "" || in.Status != "publish" {
			return ContentEntry{}, &adminerr.Error{Status: 422, Message: "A new policy needs a URL handle, text and published status."}
		}
		raw, err := json.Marshal(ContentInput{Title: in.Title, Slug: slug, Content: body, Status: in.Status})
		if err != nil {
			return ContentEntry{}, err
		}
		id, err = q.CreateContentEntry(ctx, sqlc.CreateContentEntryParams{Kind: "page", Entry: raw})
		if slugTaken(err) {
			return ContentEntry{}, &adminerr.Error{Status: 422, Code: "slug_taken", Message: "Another page already uses this URL handle. Choose a different one."}
		}
		if err != nil {
			return ContentEntry{}, err
		}
	} else {
		rev, err := entryRevision(ctx, q, store, "page", id, version)
		if err != nil {
			return ContentEntry{}, err
		}
		n, err := q.UpdatePolicyPage(ctx, sqlc.UpdatePolicyPageParams{PageID: id, ExpectedVersion: rev, PageTitle: in.Title, Body: body, PageStatus: in.Status})
		if err != nil {
			return ContentEntry{}, err
		}
		if n != 1 {
			return ContentEntry{}, &adminerr.ConflictError{}
		}
	}
	result, err := readEntries(ctx, q, sqlc.ReadContentEntriesParams{Kind: "page", EntryID: id, PageSize: 1})
	if err != nil {
		return ContentEntry{}, err
	}
	if len(result.Items) != 1 {
		return ContentEntry{}, &adminerr.ConflictError{}
	}
	return result.Items[0], nil
}
