package reviews

import (
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var ErrInvalidIntake = errors.New("invalid review intake request")
var fileReviewKey = regexp.MustCompile(`^[a-f0-9]{64}$`)

// ImportProductResolver matches references in the scope's catalog: by ID, then SKU, then handle,
// returning the product of a variant. An unknown or ambiguous reference is omitted or zero.
type ImportProductResolver func(context.Context, RecordScope, []ImportProduct) (map[ImportProduct]int64, error)

func validReviewString(s string, minLen, maxLen int) bool {
	n := utf8.RuneCountInString(s)
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0) && n >= minLen && n <= maxLen
}

type fileReview struct {
	ImportRow
	ProductID int64     `json:"product_id"`
	CreatedAt time.Time `json:"created_at"`
}

func prepareFileReview(row ImportRow, now time.Time) (fileReview, string) {
	r := fileReview{ImportRow: row}
	r.Body = strings.TrimSpace(r.Body)
	r.Author = strings.TrimSpace(r.Author)
	r.Title = strings.TrimSpace(r.Title)
	r.Reply = strings.TrimSpace(r.Reply)
	r.Email = strings.ToLower(strings.TrimSpace(r.Email))
	switch {
	case r.Line < 0:
		return r, "line"
	case !fileReviewKey.MatchString(r.Key):
		return r, "key"
	case r.Product.ID < 0 || !validReviewString(r.Product.SKU, 0, 100) || !validReviewString(r.Product.Handle, 0, 200) || r.Product == (ImportProduct{}):
		return r, "product"
	case r.Rating < 1 || r.Rating > 5:
		return r, "rating"
	case !validReviewString(r.Body, 1, 5000):
		return r, "body"
	case !validReviewString(r.Author, 1, 100):
		return r, "author"
	case !validReviewString(r.Title, 0, 200):
		return r, "title"
	case !validReviewString(r.Reply, 0, 5000):
		return r, "reply"
	case r.Source != "" && r.Source != "csv" && r.Source != "judgeme":
		return r, "source"
	}
	if r.Email != "" {
		a, err := mail.ParseAddress(r.Email)
		if err != nil || a.Address != r.Email || !validReviewString(r.Email, 1, 254) {
			return r, "email"
		}
	}
	d, err := time.Parse(time.RFC3339, r.Date)
	if err != nil {
		d, err = time.Parse(time.DateOnly, r.Date)
	}
	if err != nil || len(r.Date) > 40 || d.Before(time.Date(1995, 1, 1, 0, 0, 0, 0, time.UTC)) || d.After(now.Add(24*time.Hour)) {
		return r, "date"
	}
	r.CreatedAt = d.UTC()
	if len(r.Photos) > 5 {
		return r, "photos"
	}
	for _, photo := range r.Photos {
		u, err := url.ParseRequestURI(photo)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(photo) > 2000 || strings.ContainsAny(photo, " \t\r\n") {
			return r, "photos"
		}
	}
	// Keep remote URLs (which may contain temporary credentials) out of the DB batch.
	r.Photos = nil
	return r, ""
}

func (s RecordStore) Import(ctx context.Context, scope RecordScope, in ImportRequest, resolve ImportProductResolver, photoIntake *ImportPhotos) ([]ImportResult, error) {
	if s.DB == nil || resolve == nil || scope.Store == uuid.Nil || scope.Source == uuid.Nil || len(in.Rows) < 1 || len(in.Rows) > 25 || (in.Status != "" && in.Status != "approve" && in.Status != "hold") {
		return nil, ErrInvalidIntake
	}
	out := make([]ImportResult, len(in.Rows))
	rows := make([]fileReview, len(in.Rows))
	var refs []ImportProduct
	photos := 0
	now := time.Now()
	for i, row := range in.Rows {
		photos += len(row.Photos)
		if photos > 25 {
			return nil, ErrInvalidIntake
		}
		r, field := prepareFileReview(row, now)
		out[i] = ImportResult{Line: row.Line, Key: row.Key}
		if field != "" {
			out[i].Outcome, out[i].Field, out[i].Error = "invalid", field, "Invalid review "+field+"."
			continue
		}
		rows[i] = r
		refs = append(refs, r.Product)
	}
	if len(refs) == 0 {
		return out, nil
	}
	matches, err := resolve(ctx, scope, refs)
	if err != nil {
		return nil, err
	}
	var batch []fileReview
	var keys []string
	seen := map[string]bool{}
	for i, r := range rows {
		if out[i].Outcome != "" {
			continue
		}
		r.ProductID = matches[r.Product]
		if r.ProductID < 1 {
			out[i].Outcome, out[i].Field, out[i].Error = "invalid", "product", "No matching product in this store."
			continue
		}
		out[i].ProductID, out[i].Outcome = r.ProductID, "ready"
		if !seen[r.Key] {
			batch = append(batch, r)
			keys = append(keys, r.Key)
			seen[r.Key] = true
		}
	}
	if len(batch) == 0 {
		return out, nil
	}
	q := sqlc.New(s.DB)
	created := map[string]bool{}
	var tx pgx.Tx
	if !in.DryRun {
		tx, err = s.DB.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(ctx)
		q = sqlc.New(tx)
		data, err := json.Marshal(batch)
		if err != nil {
			return nil, err
		}

		status := "approved"
		if in.Status == "hold" {
			status = "unapproved"
		}
		inserted, err := q.InsertFileReviewBatch(ctx, sqlc.InsertFileReviewBatchParams{SourceID: scope.Source, Batch: data, Status: status})
		if err != nil {
			return nil, err
		}
		for _, key := range inserted {
			created[key] = true
		}
	}
	// A fresh snapshot includes a concurrent winner of ON CONFLICT DO NOTHING.
	found, err := q.FindImportedReviewKeys(ctx, sqlc.FindImportedReviewKeysParams{SourceID: scope.Source, Keys: keys})
	if err != nil {
		return nil, err
	}
	if tx != nil {
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
	}
	photoCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	byKey := map[string]sqlc.FindImportedReviewKeysRow{}
	for _, r := range found {
		byKey[r.Key] = r
	}
	for i, r := range out {
		if r.Outcome != "ready" {
			continue
		}
		if item, ok := byKey[r.Key]; ok {
			out[i].ReviewID, out[i].ProductID, out[i].Outcome = item.ID, item.ProductID, "exists"
			if created[r.Key] {
				out[i].Outcome = "created"
				delete(created, r.Key)
				if urls := in.Rows[i].Photos; len(urls) > 0 {
					out[i].Warnings = photoIntake.ingest(photoCtx, scope, item.ID, urls)
				}
			} else if len(in.Rows[i].Photos) > 0 {
				out[i].Warnings = []string{"Existing review: photos were not imported again."}
			}
		} else if !in.DryRun {
			out[i].Outcome, out[i].Error = "failed", "Review no longer exists. Run the import again."
		}
	}
	return out, nil
}
