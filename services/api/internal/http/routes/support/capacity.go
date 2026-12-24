package support

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/domain/support"
)

type SupportCapacityLimits struct {
	RetentionDays    int32 `json:"retention_days" enum:"30,90,180,365"`
	DailyUploadBytes int64 `json:"daily_upload_bytes" minimum:"5242880" maximum:"1099511627776"`
}
type SupportCapacityUpdate struct {
	SupportCapacityLimits
	ExpectedVersion int64  `json:"expected_version" minimum:"0"`
	IdempotencyKey  string `json:"idempotency_key" minLength:"1" maxLength:"96" pattern:"^[!-~]+$"`
	ConfirmExpiry   bool   `json:"confirm_expiry,omitempty"`
}

func (h *Handler) registerCapacity(api huma.API) {
	const path = "/api/v1/support/capacity"
	op := func(id, method, suffix, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path + suffix, Summary: summary, Tags: []string{"support"}, MaxBodyBytes: 1024}
	}
	huma.Register(api, op("getSupportCapacity", "GET", "", "Read support retention, upload allowance and recent usage"), func(ctx context.Context, _ *struct{}) (*output[support.Capacity], error) {
		if err := identity.Permit(ctx, "integrations.manage"); err != nil {
			return nil, err
		}
		return answer(h.s.Capacity(ctx))
	})
	huma.Register(api, op("previewSupportCapacity", "POST", "/preview", "Count support records that would expire"), func(ctx context.Context, in *struct{ Body SupportCapacityLimits }) (*output[support.CapacityImpact], error) {
		if err := identity.Permit(ctx, "integrations.manage"); err != nil {
			return nil, err
		}
		return answer(h.s.PreviewCapacity(ctx, support.CapacityChange{RetentionDays: in.Body.RetentionDays, DailyUploadBytes: in.Body.DailyUploadBytes}))
	})
	huma.Register(api, op("changeSupportCapacity", "PUT", "", "Set retention and daily upload allowance for this store"), func(ctx context.Context, in *struct{ Body SupportCapacityUpdate }) (*output[support.CapacityPolicy], error) {
		if err := identity.Permit(ctx, "integrations.manage"); err != nil {
			return nil, err
		}
		owner, err := identity.User(ctx)
		if err != nil {
			return nil, err
		}
		b := in.Body
		return answer(h.s.ChangeCapacity(ctx, owner, support.CapacityChange{RetentionDays: b.RetentionDays, DailyUploadBytes: b.DailyUploadBytes, ExpectedVersion: b.ExpectedVersion, IdempotencyKey: b.IdempotencyKey, ConfirmExpiry: b.ConfirmExpiry}))
	})
}
