package support

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/domain/builtinapps"
)

func (h *Handler) Provider() builtinapps.Provider { return h.s }

func (h *Handler) registerSettings(api huma.API) {
	op := huma.Operation{
		OperationID: "setSupportApp", Method: "PUT", Path: "/api/v1/builtin-apps/support",
		Tags: []string{"builtin-apps"}, Summary: "Open or close visitor access to the support app", MaxBodyBytes: 1024,
	}
	huma.Register(api, op, func(ctx context.Context, in *struct {
		Body struct {
			Enabled bool `json:"enabled"`
		}
	}) (*output[builtinapps.App], error) {
		if err := identity.Permit(ctx, "integrations.manage"); err != nil {
			return nil, err
		}
		if err := h.s.SetEnabled(ctx, in.Body.Enabled); err != nil {
			return nil, problem(err)
		}
		return answer(h.s.App(ctx))
	})
}
