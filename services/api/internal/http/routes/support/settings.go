package support

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/domain/support"
)

type SupportSettings support.Settings

type SupportSettingsUpdate struct {
	InstallationID  string `json:"installation_id,omitempty" format:"uuid"`
	Enabled         bool   `json:"enabled"`
	ExpectedVersion int64  `json:"expected_version" minimum:"0"`
	IdempotencyKey  string `json:"idempotency_key" minLength:"1" maxLength:"96" pattern:"^[!-~]+$"`
}

func (h *Handler) registerVisitorAccess(api huma.API) {
	const path = "/api/v1/support/settings"
	huma.Register(api, huma.Operation{
		OperationID: "getSupportSettings", Method: "GET", Path: path, Tags: []string{"support"},
		Summary: "Read visitor access to customer support",
	}, func(ctx context.Context, _ *struct{}) (*output[SupportSettings], error) {
		if err := identity.Permit(ctx, "integrations.manage"); err != nil {
			return nil, err
		}
		settings, err := h.s.Settings(ctx)
		return answer(SupportSettings(settings), err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "updateSupportSettings", Method: "PUT", Path: path, Tags: []string{"support"},
		Summary: "Open or close visitor access to customer support", MaxBodyBytes: 1024,
	}, func(ctx context.Context, in *struct{ Body SupportSettingsUpdate }) (*output[SupportSettings], error) {
		if err := identity.Permit(ctx, "integrations.manage"); err != nil {
			return nil, err
		}
		owner, err := identity.User(ctx)
		if err != nil {
			return nil, err
		}
		settings, err := h.s.UpdateSettings(ctx, owner, support.SettingsCommand(in.Body))
		return answer(SupportSettings(settings), err)
	})
}
