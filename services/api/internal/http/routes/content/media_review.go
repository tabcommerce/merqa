package content

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	module "tabcommerce.io/api/internal/modules/content"
	platformhttp "tabcommerce.io/platform/http"
)

type mediaCleanupOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[[]module.MediaCleanupReview]
}

func (h *Handler) registerMediaReviews(api huma.API) {
	const path = "/api/v1/media-settings/cleanup"
	huma.Register(api, huma.Operation{OperationID: "listMediaCleanupReviews", Method: "GET", Path: path, Tags: []string{"settings"}, Errors: []int{401, 403, 422}, Summary: "List up to 100 blocked media cleanup operations"}, func(ctx context.Context, in *struct {
		After uuid.UUID `query:"after" format:"uuid" doc:"Last generation returned on the previous page"`
	}) (*mediaCleanupOutput, error) {
		if _, err := identity.Store(ctx); err != nil {
			return nil, err
		}
		items, err := h.service.MediaCleanupReviews(ctx, in.After)
		if err != nil {
			return nil, wooerr.Map(err)
		}
		return &mediaCleanupOutput{CacheControl: "private, no-store", Body: platformhttp.Data(items)}, nil
	})
	huma.Register(api, huma.Operation{OperationID: "resolveMediaCleanupReview", Method: "POST", Path: path + "/{generation}", Tags: []string{"settings"}, Errors: []int{401, 403, 409, 422}, DefaultStatus: 204, Summary: "Retry cleanup on verified storage or record why the object will be retained"}, func(ctx context.Context, in *struct {
		Generation uuid.UUID `path:"generation" format:"uuid"`
		Body       module.MediaCleanupDecision
	}) (*struct{}, error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		return nil, mediaWriteError(h.service.ResolveMediaCleanupReview(ctx, actor, in.Generation, in.Body))
	})
}
