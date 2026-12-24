package support

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/domain/support"
)

type SupportDutyUpdate struct {
	Paused          bool   `json:"paused"`
	ExpectedVersion int64  `json:"expected_version" minimum:"0"`
	IdempotencyKey  string `json:"idempotency_key" minLength:"1" maxLength:"96" pattern:"^[!-~]+$"`
}

func (h *Handler) registerDuty(api huma.API) {
	const path = "/api/v1/support/duty"
	huma.Register(api, huma.Operation{
		OperationID: "getSupportDuty", Method: "GET", Path: path, Tags: []string{"support"},
		Summary: "Inspect automation, recent queue reads and waiting conversations",
	}, func(ctx context.Context, _ *struct{}) (*output[support.DutyStatus], error) {
		if err := identity.Permit(ctx, "integrations.manage"); err != nil {
			return nil, err
		}
		return answer(h.s.Duty(ctx))
	})
	huma.Register(api, huma.Operation{
		OperationID: "updateSupportDuty", Method: "PUT", Path: path, Tags: []string{"support"},
		Summary: "Pause or resume automatic replies across the store", MaxBodyBytes: 1024,
	}, func(ctx context.Context, in *struct{ Body SupportDutyUpdate }) (*output[support.DutySettings], error) {
		if err := identity.Permit(ctx, "integrations.manage"); err != nil {
			return nil, err
		}
		owner, err := identity.User(ctx)
		if err != nil {
			return nil, err
		}
		return answer(h.s.SetDuty(ctx, owner, support.DutyCommand(in.Body)))
	})
}
