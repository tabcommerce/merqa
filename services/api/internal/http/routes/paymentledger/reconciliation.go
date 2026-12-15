package paymentledger

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/paymentledger/reconcile"
)

type findingPage struct {
	Body struct {
		Findings []reconcile.FindingSummary `json:"findings"`
	}
}

func registerReconciliation(api huma.API, admin reconcile.Admin) {
	owner := func(ctx context.Context) error {
		access, err := identity.Access(ctx)
		if err != nil {
			return err
		}
		if access.Role != "owner" {
			return huma.Error403Forbidden("store owner required")
		}
		return nil
	}
	const path = "/api/v1/payment-reconciliation"
	op := func(id, method, suffix, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path + suffix, Summary: summary, Tags: []string{"payments"}, Errors: []int{401, 403, 404, 422, 503}, Middlewares: huma.Middlewares{func(ctx huma.Context, next func(huma.Context)) {
			ctx.SetHeader("Cache-Control", "private, no-store")
			next(ctx)
		}}}
	}
	huma.Register(api, op("listPaymentReconciliationFindings", "GET", "/findings", "List reconciliation findings"), func(ctx context.Context, in *struct {
		After int64 `query:"after" minimum:"0"`
	}) (*findingPage, error) {
		if err := owner(ctx); err != nil {
			return nil, err
		}
		rows, err := admin.List(ctx, in.After)
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("findings unavailable")
		}
		out := new(findingPage)
		out.Body.Findings = rows
		return out, nil
	})
	huma.Register(api, op("requestPaymentReconciliation", "POST", "/runs", "Queue a reconciliation of active payment accounts"), func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		if err := owner(ctx); err != nil {
			return nil, err
		}
		if err := admin.Request(ctx); err != nil {
			return nil, huma.Error503ServiceUnavailable("reconciliation unavailable")
		}
		return nil, nil
	})
	huma.Register(api, op("acknowledgePaymentReconciliation", "POST", "/findings/{id}/acknowledge", "Acknowledge a payment discrepancy"), func(ctx context.Context, in *struct {
		ID int64 `path:"id" minimum:"1"`
	}) (*struct{}, error) {
		if err := owner(ctx); err != nil {
			return nil, err
		}
		ok, err := admin.Acknowledge(ctx, in.ID)
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("finding unavailable")
		}
		if !ok {
			return nil, huma.Error404NotFound("open finding not found")
		}
		return nil, nil
	})
}
