package reviews

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/publichttp"
)

// ImportPhotos is per authenticated import. Only the catalog-matched newly inserted
// root supplies a review ID. No destination or credentials come from CSV.
type ImportPhotos struct {
	issuer    MediaIssuer
	authority MediaAuthority
	transport http.RoundTripper
}

func NewImportPhotos(issuer MediaIssuer, scope RecordScope) *ImportPhotos {
	return &ImportPhotos{issuer: issuer, authority: MediaAuthority{StoreID: scope.Store, SourceID: scope.Source}, transport: publichttp.New(false).Transport}
}

func (p *ImportPhotos) ingest(ctx context.Context, scope RecordScope, reviewID int64, urls []string) []string {
	if p == nil || p.transport == nil || p.issuer.DB == nil || p.authority.StoreID != scope.Store || p.authority.SourceID != scope.Source {
		return []string{"Photos skipped: photo storage is not set up for this store."}
	}
	a := p.authority
	a.ReviewID = reviewID
	seen := map[string]bool{}
	var warnings []string
	queued := false
	for pos, raw := range urls {
		if seen[raw] {
			continue
		}
		seen[raw] = true
		if err := p.ingestOne(ctx, a, raw); err != nil {
			// Errors from an origin or object store can contain sensitive URLs. Only use fixed messages.
			msg := "could not fetch or stage this photo"
			switch {
			case errors.Is(err, publichttp.ErrUnsafe):
				msg = "a public HTTPS URL is required"
			case errors.Is(err, model.ErrInvalidMedia):
				msg = "expected a JPEG, PNG or WebP of at most 5 MiB"
			case errors.Is(err, ErrMediaAuthority), errors.Is(err, ErrMediaEntitlement):
				msg = "photo import is not authorized"
			case errors.Is(err, ErrMediaQuota), errors.Is(err, ErrMediaSlots):
				msg = "the store's media allowance or review photo limit was reached"
			}
			warnings = append(warnings, fmt.Sprintf("Photo %d skipped: %s.", pos+1, msg))
		} else {
			queued = true
		}
	}
	if queued {
		warnings = append(warnings, "Submitted photos await validation and approval. Only validated photos can be attached.")
	}
	return warnings
}

func (p *ImportPhotos) ingestOne(ctx context.Context, a MediaAuthority, raw string) error {
	if err := publichttp.ValidateURL(raw); err != nil {
		return err
	}
	// Reject revoked authority, retention, exhausted quota/slots BEFORE contacting an origin.
	// No transaction or lock spans the GET or PUT. Issue rechecks after the GET.
	var remaining int64
	err := p.issuer.withBudget(ctx, a, func(q *sqlc.Queries, quota, used int64, _ time.Time) error {
		remaining = quota - used
		if remaining < 1 {
			return ErrMediaQuota
		}
		slots, err := q.CountReviewMediaSlots(ctx, sqlc.CountReviewMediaSlotsParams{SourceID: a.SourceID, ReviewID: a.ReviewID})
		if err == nil && slots.Photos >= model.MaxReviewPhotos {
			return ErrMediaSlots
		}
		return err
	})
	if err != nil {
		return err
	}
	body, mime, err := p.fetch(ctx, raw, remaining)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(body)
	grant, err := p.issuer.Issue(ctx, a, MediaUploadRequest{RequestID: uuid.New(), ContentType: mime, Length: int64(len(body)), SHA256: hex.EncodeToString(digest[:])})
	if err != nil {
		return err
	}
	if err = p.issuer.stage(ctx, grant, mime, body); err != nil {
		return err
	}
	_, err = p.issuer.Complete(ctx, a, grant.ID)
	return err // queued, not validated or approved; Jobs owns both decoding and re-encoding.
}

func (p *ImportPhotos) fetch(ctx context.Context, raw string, remaining int64) ([]byte, string, error) {
	client := http.Client{Transport: p.transport, Timeout: 10 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 2 {
			return errors.New("too many photo redirects")
		}
		r.Header.Del("Referer")
		return publichttp.ValidateURL(r.URL.String())
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", errors.New("photo GET refused")
	}
	limit := min(int64(model.MaxPhotoBytes), remaining)
	if resp.ContentLength > limit {
		return nil, "", photoLimitError(remaining)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(body)) > limit {
		return nil, "", photoLimitError(remaining)
	}
	mime := http.DetectContentType(body)
	switch mime {
	case "image/jpeg", "image/png", "image/webp":
		return body, mime, nil
	default:
		return nil, "", model.ErrInvalidMedia
	}
}

func photoLimitError(remaining int64) error {
	if remaining < model.MaxPhotoBytes {
		return ErrMediaQuota
	}
	return model.ErrInvalidMedia
}
