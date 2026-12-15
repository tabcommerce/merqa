package developer

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	themeroutes "tabcommerce.io/api/internal/http/routes/themes"
	"tabcommerce.io/api/internal/modules/editor"
	"tabcommerce.io/api/internal/modules/themes"
	platformhttp "tabcommerce.io/platform/http"
)

type publicationReviewInput struct {
	BearerInput
	ThemeID    uuid.UUID `path:"theme_id"`
	RevisionID uuid.UUID `query:"revision"`
}
type publishInput struct {
	BearerInput
	ThemeID uuid.UUID `path:"theme_id"`
	Body    themes.PublishRequest
}
type publicationInput struct {
	BearerInput
	OperationID uuid.UUID `path:"operation_id"`
}
type publicationReviewOutput struct {
	Body platformhttp.Envelope[themes.PublicationReview]
}
type publicationOutput struct {
	Body platformhttp.Envelope[themes.Publication]
}
type previewOutput struct {
	Body platformhttp.Envelope[editor.PreviewSession]
}

func (h *Handler) registerPublications(api huma.API) {
	op := func(id, method, path string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/developer" + path, Tags: []string{"developer"}, MaxBodyBytes: 4096, Errors: []int{401, 404, 409, 429, 503}, Middlewares: huma.Middlewares{func(c huma.Context, next func(huma.Context)) {
			c.SetHeader("Cache-Control", "private, no-store")
			c.SetHeader("Referrer-Policy", "no-referrer")
			next(c)
		}}}
	}
	huma.Register(api, op("reviewDeveloperPublication", "GET", "/themes/{theme_id}/publication-review"), h.reviewPublication)
	huma.Register(api, op("publishDeveloperTheme", "POST", "/themes/{theme_id}/publish"), h.publishTheme)
	huma.Register(api, op("getDeveloperPublication", "GET", "/publications/{operation_id}"), h.publicationStatus)
	huma.Register(api, op("createDeveloperRevisionPreview", "POST", "/revisions/{revision_id}/preview"), h.previewRevision)
}
func (h *Handler) reviewPublication(ctx context.Context, in *publicationReviewInput) (*publicationReviewOutput, error) {
	id, e := h.bearerScope(ctx, &in.BearerInput, "theme.read")
	if e != nil {
		return nil, e
	}
	review, e := h.themes.PublicationReview(ctx, id.StoreID, in.ThemeID, in.RevisionID)
	if e != nil {
		return nil, themeroutes.MapError(e)
	}
	return &publicationReviewOutput{Body: platformhttp.Data(review)}, nil
}
func (h *Handler) publishTheme(ctx context.Context, in *publishInput) (*publicationOutput, error) {
	id, e := h.bearerScope(ctx, &in.BearerInput, "theme.publish")
	if e != nil {
		return nil, e
	}
	if !h.themes.DevelopmentEnabled() {
		return nil, themeroutes.MapError(themes.ErrDevelopmentDisabled)
	}
	receipt, e := h.themes.PublishRevision(themes.WithActor(ctx, id.UserID), id.StoreID, in.ThemeID, in.Body)
	if e != nil {
		return nil, themeroutes.MapError(e)
	}
	return &publicationOutput{Body: platformhttp.Data(receipt)}, nil
}
func (h *Handler) publicationStatus(ctx context.Context, in *publicationInput) (*publicationOutput, error) {
	id, e := h.bearerScope(ctx, &in.BearerInput, "theme.publish")
	if e != nil {
		return nil, e
	}
	receipt, e := h.themes.PublicationStatus(ctx, id.StoreID, in.OperationID)
	if e != nil {
		return nil, themeroutes.MapError(e)
	}
	return &publicationOutput{Body: platformhttp.Data(receipt)}, nil
}
func (h *Handler) previewRevision(ctx context.Context, in *RevisionInput) (*previewOutput, error) {
	id, e := h.bearerScope(ctx, &in.BearerInput, "theme.preview")
	if e != nil {
		return nil, e
	}
	if h.editor == nil || !h.themes.DevelopmentEnabled() {
		return nil, themeroutes.MapError(themes.ErrDevelopmentDisabled)
	}
	session, e := h.editor.CreateRevisionPreview(ctx, id.StoreID, in.RevisionID)
	if e != nil {
		if e == editor.ErrNotFound {
			return nil, themeroutes.MapError(themes.ErrNotFound)
		}
		if e == editor.ErrPreviewQuota {
			return nil, platformhttp.NewHumaError(429, "preview_quota", e.Error())
		}
		return nil, themeroutes.MapError(e)
	}
	return &previewOutput{Body: platformhttp.Data(session)}, nil
}
