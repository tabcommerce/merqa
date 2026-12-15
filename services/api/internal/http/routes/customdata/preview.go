package customdata

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/customdata"
)

type ObjectPreviewInput struct {
	ID   string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Body struct {
		ThemeID uuid.UUID `json:"theme_id"`
		Kind    string    `json:"kind,omitempty" enum:"editor,link" default:"link"`
	}
}

func (h *Handler) ObjectPreview(ctx context.Context, in *ObjectPreviewInput) (*output[customdata.PreviewResult], error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.service.Preview(ctx, store, in.Body.ThemeID, in.ID, in.Body.Kind)
	return reply(result, err)
}
func (h *Handler) registerObjectPreview(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "customDataObjectPreview", Method: "POST", Path: "/api/v1/metaobjects/{id}/preview", Summary: "Create a private draft preview", Tags: []string{"Custom data"}, Errors: []int{401, 403, 404, 409, 422, 429, 503, 504}}, h.ObjectPreview)
}
