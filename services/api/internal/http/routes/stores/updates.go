package stores

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/systemupdates"
	platformhttp "tabcommerce.io/platform/http"
)

type updateOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[systemupdates.UpdateStatus]
}
type updateInput struct{ Body systemupdates.Command }

func registerUpdates(api huma.API) {
	const path = "/api/v1/system-updates"
	huma.Register(api, huma.Operation{OperationID: "getSystemUpdates", Method: http.MethodGet, Path: path, Tags: []string{"stores"}, Summary: "Read local software update status as the owner", Errors: []int{401, 403, 503}}, func(ctx context.Context, _ *struct{}) (*updateOutput, error) { return updateRequest(ctx, nil) })
	huma.Register(api, huma.Operation{OperationID: "requestSystemUpdate", Method: http.MethodPost, Path: path, Tags: []string{"stores"}, Summary: "Queue a software update action as the owner", MaxBodyBytes: 1024, Errors: []int{401, 403, 409, 422, 503}}, func(ctx context.Context, in *updateInput) (*updateOutput, error) { return updateRequest(ctx, &in.Body) })
}

func updateRequest(ctx context.Context, cmd *systemupdates.Command) (*updateOutput, error) {
	if _, e := owner(ctx); e != nil {
		return nil, e
	}
	if _, ok := identity.Session(ctx); !ok {
		return nil, huma.Error403Forbidden("Owner session required")
	}
	status, e := systemupdates.Request(cmd)
	switch e {
	case nil:
		return &updateOutput{CacheControl: "private, no-store", Body: platformhttp.Envelope[systemupdates.UpdateStatus]{Data: status}}, nil
	case systemupdates.ErrInput:
		return nil, huma.Error422UnprocessableEntity("Invalid update options")
	case systemupdates.ErrConflict:
		return nil, huma.Error409Conflict("Update status changed. Refresh and try again.")
	default:
		return nil, huma.Error503ServiceUnavailable("System updates are unavailable")
	}
}
