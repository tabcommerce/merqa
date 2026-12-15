package themes

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
)

type snapshotInput struct {
	ThemeID     uuid.UUID `path:"theme_id"`
	IfNoneMatch string    `header:"If-None-Match"`
}

func (h *Handler) registerSnapshot(api huma.API) {
	op := huma.Operation{
		OperationID: "getThemeSnapshot",
		Method:      http.MethodGet,
		Path:        "/api/v1/themes/{theme_id}/snapshot",
		Summary:     "Read the latest private desktop preview snapshot for a store theme",
		Tags:        []string{"themes"},
		Errors:      []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound},
		Responses: map[string]*huma.Response{
			"200": {
				Description: "Private JPEG or PNG desktop snapshot of the theme",
				Content: map[string]*huma.MediaType{
					"image/jpeg": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
					"image/png":  {Schema: &huma.Schema{Type: "string", Format: "binary"}},
				},
			},
			"304": {Description: "Snapshot unchanged for the given ETag"},
		},
	}
	huma.Register(api, op, func(ctx context.Context, in *snapshotInput) (*huma.StreamResponse, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		snap, err := h.themes.ReadSnapshot(ctx, store, in.ThemeID)
		if err != nil {
			return nil, MapError(err)
		}
		return &huma.StreamResponse{Body: func(hc huma.Context) {
			hc.SetHeader("Cache-Control", "private, max-age=300")
			hc.SetHeader("X-Content-Type-Options", "nosniff")
			hc.SetHeader("ETag", snap.ETag)
			if in.IfNoneMatch != "" && in.IfNoneMatch == snap.ETag {
				hc.SetStatus(http.StatusNotModified)
				return
			}
			hc.SetHeader("Content-Type", snap.ContentType)
			hc.SetStatus(http.StatusOK)
			_, _ = hc.BodyWriter().Write(snap.Body)
		}}, nil
	})
}
