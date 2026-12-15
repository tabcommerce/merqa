package themes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/themedev"
)

var ErrPublicationChanged = themedev.ErrPublicationChanged
var ErrPublicationPinned = errors.New("theme is retained by the current or previous publication")

type PublicationReview struct {
	Candidate    themedev.Revision  `json:"candidate"`
	Main         *themedev.Revision `json:"main,omitempty"`
	Source       *themedev.Revision `json:"source,omitempty"`
	SourceBaseID string             `json:"source_base_id"`
	SourceDrift  bool               `json:"source_drift"`
}
type PublishRequest themedev.PublicationRequest

func (r PublicationReview) Request(operation uuid.UUID, ack bool) PublishRequest {
	req := PublishRequest{OperationID: operation, RevisionID: uuid.MustParse(r.Candidate.ID), AcknowledgeSourceDrift: ack}
	if r.Main != nil {
		theme, id := uuid.MustParse(r.Main.ThemeID), uuid.MustParse(r.Main.ID)
		req.ExpectedMainThemeID = &theme
		req.ExpectedMainRevisionID = &id
	}
	if r.Source != nil {
		id := uuid.MustParse(r.Source.ID)
		req.ExpectedSourceRevisionID = &id
	}
	return req
}

type Publication struct {
	OperationID        string    `json:"operation_id"`
	State              string    `json:"state"`
	ThemeID            string    `json:"theme_id"`
	RevisionID         string    `json:"revision_id"`
	PreviousRevisionID string    `json:"previous_revision_id,omitempty"`
	Version            int64     `json:"version"`
	CreatedAt          time.Time `json:"created_at"`
	ObservedCurrent    bool      `json:"observed_current"`
}

func publicationDTO(p sqlc.ThemePublication) Publication {
	out := Publication{OperationID: p.ID.String(), State: "committed", ThemeID: p.ThemeID.String(), RevisionID: p.RevisionID.String(), Version: p.ThemeVersion, CreatedAt: p.CreatedAt}
	if p.PreviousRevisionID.Valid {
		out.PreviousRevisionID = uuid.UUID(p.PreviousRevisionID.Bytes).String()
	}
	return out
}
func publicationReview(ctx context.Context, q *sqlc.Queries, store, theme, revision uuid.UUID) (PublicationReview, error) {
	var out PublicationReview
	current, e := q.GetTheme(ctx, theme)
	if e != nil {
		return out, notFound(e)
	}
	candidate, e := q.LatestThemeRevision(ctx, theme)
	if e != nil {
		return out, notFound(e)
	}
	if candidate.ThemeVersion != current.Version || (revision != uuid.Nil && candidate.ID != revision) {
		return out, fmt.Errorf("%w: candidate changed", ErrPublicationChanged)
	}
	out.Candidate = revisionDTO(candidate)
	main, e := q.CurrentMainRevision(ctx)
	if e == nil {
		r := revisionDTO(main)
		out.Main = &r
	} else if !errors.Is(e, pgx.ErrNoRows) {
		return out, e
	}
	origin, e := q.GetThemeOrigin(ctx, theme)
	if errors.Is(e, pgx.ErrNoRows) {
		return out, nil
	}
	if e != nil {
		return out, e
	}
	out.SourceBaseID = origin.SourceRevisionID.String()
	source, e := q.LatestThemeRevision(ctx, origin.SourceThemeID)
	if errors.Is(e, pgx.ErrNoRows) {
		out.SourceDrift = true
		return out, nil
	}
	if e != nil {
		return out, e
	}
	r := revisionDTO(source)
	out.Source = &r
	out.SourceDrift = source.ID != origin.SourceRevisionID
	return out, nil
}
func (s *Service) PublicationReview(ctx context.Context, store, theme, revision uuid.UUID) (PublicationReview, error) {
	var out PublicationReview
	e := s.readTx(ctx, store, func(q *sqlc.Queries) error {
		var e error
		out, e = publicationReview(ctx, q, store, theme, revision)
		return e
	})
	return out, e
}
func validatePublication(review PublicationReview, req PublishRequest) error {
	expected := review.Request(req.OperationID, req.AcknowledgeSourceDrift)
	return themedev.ValidatePublication(themedev.PublicationState{Candidate: expected.RevisionID, Current: true, MainTheme: expected.ExpectedMainThemeID, MainRevision: expected.ExpectedMainRevisionID, SourceRevision: expected.ExpectedSourceRevisionID, SourceDrift: review.SourceDrift}, themedev.PublicationRequest(req))
}
func (s *Service) PublicationStatus(ctx context.Context, store, operation uuid.UUID) (Publication, error) {
	var out Publication
	e := s.readTx(ctx, store, func(q *sqlc.Queries) error {
		p, e := q.GetThemePublication(ctx, operation)
		if e != nil {
			return notFound(e)
		}
		out = publicationDTO(p)
		main, e := q.CurrentMainRevision(ctx)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		out.ObservedCurrent = main.ID == p.RevisionID
		return nil
	})
	return out, e
}
func (s *Service) PublishRevision(ctx context.Context, store, themeID uuid.UUID, req PublishRequest) (Publication, error) {
	if req.OperationID == uuid.Nil || req.RevisionID == uuid.Nil {
		return Publication{}, ErrPublicationChanged
	}
	requestHash := themedev.PublicationHash(themeID, themedev.PublicationRequest(req))
	q := sqlc.New(s.deps.DB)
	old, e := q.GetThemePublication(ctx, req.OperationID)
	if e == nil {
		if !bytes.Equal(old.RequestHash, requestHash) {
			return Publication{}, ErrPublicationChanged
		}
		return s.PublicationStatus(ctx, store, req.OperationID)
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return Publication{}, e
	}
	// Bridge capability lookup runs before transactional locks. The immutable
	// candidate/version is compared again under those locks before the swap.
	review, e := s.PublicationReview(ctx, store, themeID, req.RevisionID)
	if e != nil {
		return Publication{}, e
	}
	_, docs, e := s.Documents(ctx, store, themeID)
	if e != nil {
		return Publication{}, e
	}
	mem := memTheme{docs: map[string][]byte{}}
	for _, d := range docs {
		mem.docs[d.Path] = d.Content
	}
	if _, e = requiresCustomData(ctx, mem); e != nil {
		return Publication{}, e
	}
	var out Publication
	e = s.inTx(ctx, store, func(q *sqlc.Queries) error {
		old, e := q.GetThemePublication(ctx, req.OperationID)
		if e == nil {
			if !bytes.Equal(old.RequestHash, requestHash) {
				return ErrPublicationChanged
			}
			out = publicationDTO(old)
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		if _, e = q.LockStoreThemes(ctx); e != nil {
			return e
		}
		review, e = publicationReview(ctx, q, store, themeID, req.RevisionID)
		if e != nil {
			return e
		}
		if e = validatePublication(review, req); e != nil {
			return e
		}
		if req.ExpectedMainThemeID != nil && *req.ExpectedMainThemeID != themeID {
			if _, e = q.SetThemeRole(ctx, sqlc.SetThemeRoleParams{ID: *req.ExpectedMainThemeID, Role: "unpublished"}); e != nil {
				return e
			}
		}
		published, e := q.SetThemeRole(ctx, sqlc.SetThemeRoleParams{ID: themeID, Role: "main"})
		if e != nil {
			return e
		}
		if e = q.PinThemePublication(ctx, req.RevisionID); e != nil {
			return e
		}
		previous := pgtype.UUID{}
		if req.ExpectedMainRevisionID != nil {
			previous = pgtype.UUID{Bytes: *req.ExpectedMainRevisionID, Valid: true}
		}
		receipt, e := q.CreateThemePublication(ctx, sqlc.CreateThemePublicationParams{ID: req.OperationID, ThemeID: themeID, RevisionID: req.RevisionID, PreviousRevisionID: previous, ThemeVersion: published.Version, RequestHash: requestHash})
		if e != nil {
			return e
		}
		if e = q.EnqueueThemeSnapshot(ctx, themeID); e != nil {
			return e
		}
		if e = notifyChanged(ctx, q, published); e != nil {
			return e
		}
		out = publicationDTO(receipt)
		out.ObservedCurrent = true
		return nil
	})
	return out, e
}
func recordOrigin(ctx context.Context, q *sqlc.Queries, store, target, source, revision uuid.UUID) error {
	if revision == uuid.Nil {
		r, e := q.LatestThemeRevision(ctx, source)
		if e != nil {
			return e
		}
		revision = r.ID
	}
	return q.RecordThemeOrigin(ctx, sqlc.RecordThemeOriginParams{ThemeID: target, SourceThemeID: source, SourceRevisionID: revision})
}
