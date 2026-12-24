package orders

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/domain/downloads"
	platformhttp "tabcommerce.io/platform/http"
)

type downloadOutput struct {
	Body platformhttp.Envelope[downloads.DigitalReport]
}

func (h *Handler) registerDownloads(api huma.API) {
	const path = "/api/v1/orders/{order_id}/downloads"
	huma.Register(api, huma.Operation{OperationID: "listOrderDownloads", Method: "GET", Path: path, Tags: []string{"orders"}, Summary: "List order grants and paginated download history"}, func(ctx context.Context, in *struct {
		ID     int64  `path:"order_id" minimum:"1"`
		Before string `query:"before" maxLength:"36"`
	}) (*downloadOutput, error) { if err := identity.Permit(ctx, "orders.read"); err != nil {
		return nil, err
	}; report, err := h.orders.Downloads(ctx, in.ID, in.Before); if err != nil {
		return nil, mapError(err)
	}; return &downloadOutput{Body: platformhttp.Data(report)}, nil })
	huma.Register(api, huma.Operation{OperationID: "manageOrderDownloads", Method: "POST", Path: path, Tags: []string{"orders"}, Summary: "Reset, extend or revoke a purchased download or queue a new confirmation"}, func(ctx context.Context, in *struct {
		ID   int64 `path:"order_id" minimum:"1"`
		Body orders.DownloadAction
	}) (*struct{}, error) {
		if err := identity.Permit(ctx, "orders.write"); err != nil {
			return nil, err
		}
		a, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		if in.Body.Action == "resend" {
			if _, err := h.sender(ctx, a); err != nil {
				return nil, huma.Error409Conflict("Set up order email first.")
			}
		}
		if err := h.orders.ChangeDownload(ctx, a, in.ID, in.Body); err != nil {
			return nil, mapError(err)
		}
		return nil, nil
	})
}
