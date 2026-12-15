package publicapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/integrations"
	platformhttp "tabcommerce.io/platform/http"
)

type appWebhookPath struct {
	ID uuid.UUID `path:"webhook_id"`
}
type appWebhookCommand struct {
	ID   uuid.UUID `path:"webhook_id"`
	Body integrations.WebhookCommand
}
type appWebhookState struct {
	ID   uuid.UUID `path:"webhook_id"`
	Body struct {
		ExpectedRevision int64 `json:"expected_revision" minimum:"1"`
	}
}
type appWebhookHistory struct {
	ID     uuid.UUID `path:"webhook_id"`
	Cursor string    `query:"cursor" maxLength:"256"`
}
type appWebhookRetry struct {
	ID       uuid.UUID `path:"webhook_id"`
	Delivery uuid.UUID `path:"delivery_id"`
}
type appHookOutput[T any] struct{ Body platformhttp.Envelope[T] }
type WebhookHistory struct {
	Items          []integrations.Delivery      `json:"items"`
	NextCursor     string                       `json:"next_cursor"`
	CaptureWarning *integrations.CaptureWarning `json:"capture_warning"`
}

func (WebhookHistory) TransformSchema(_ huma.Registry, schema *huma.Schema) *huma.Schema {
	schema.Properties["capture_warning"] = &huma.Schema{AnyOf: []*huma.Schema{schema.Properties["capture_warning"], {Type: "null"}}}
	return schema
}

func appHookResult[T any](value T, e error) (*appHookOutput[T], error) {
	switch {
	case e == nil:
		return &appHookOutput[T]{Body: platformhttp.Data(value)}, nil
	case errors.Is(e, integrations.ErrWebhookNotFound):
		return nil, platformhttp.NewHumaError(404, "webhook_not_found", e.Error())
	case errors.Is(e, integrations.ErrWebhookConflict):
		return nil, platformhttp.NewHumaError(409, "webhook_conflict", e.Error())
	case errors.Is(e, integrations.ErrScope):
		return nil, platformhttp.NewHumaError(422, "application_scope", "The installation does not cover every topic.")
	case errors.Is(e, integrations.ErrInvalid):
		return nil, platformhttp.NewHumaError(422, "invalid_credential_request", "Invalid webhook command.")
	default:
		return nil, mapError(e)
	}
}

func appHistory(page integrations.Deliveries, e error) (*appHookOutput[WebhookHistory], error) {
	return appHookResult(WebhookHistory{Items: page.Items, NextCursor: page.NextCursor, CaptureWarning: page.CaptureWarning}, e)
}

func requireApp(c huma.Context, next func(huma.Context)) {
	if admission(c.Context()).InstallationID == nil {
		platformhttp.WriteEnvelope(c, platformhttp.NewHumaError(http.StatusForbidden, "app_credential_required", "An application credential is required."))
		return
	}
	next(c)
}

func (h *Handler) registerAppWebhooks(api huma.API) {
	op := func(id, method, path, summary string) huma.Operation {
		o := h.operation(id, method, "/webhooks"+path, "", summary)
		o.Middlewares = huma.Middlewares{requireApp}
		return o
	}
	const item = "/{webhook_id}"
	huma.Register(api, op("listAppWebhooks", "GET", "", "List this installation's webhooks"), func(ctx context.Context, _ *struct{}) (*appHookOutput[[]integrations.Webhook], error) {
		return appHookResult(h.tokens.AppWebhooks(ctx, admission(ctx)))
	})
	huma.Register(api, op("getAppWebhook", "GET", item, "Read a webhook without its destination"), func(ctx context.Context, in *appWebhookPath) (*appHookOutput[integrations.Webhook], error) {
		return appHookResult(h.tokens.AppWebhook(ctx, admission(ctx), in.ID))
	})
	huma.Register(api, op("commandAppWebhook", "PUT", item, "Create or update a webhook"), func(ctx context.Context, in *appWebhookCommand) (*appHookOutput[integrations.Webhook], error) {
		return appHookResult(h.tokens.AppCommandWebhook(ctx, admission(ctx), in.ID, in.Body))
	})
	for _, cmd := range []struct{ verb, state string }{{"pause", "paused"}, {"resume", "active"}, {"remove", "removed"}} {
		huma.Register(api, op(cmd.verb+"AppWebhook", "POST", item+"/"+cmd.verb, "Set webhook state to "+cmd.state), func(ctx context.Context, in *appWebhookState) (*appHookOutput[integrations.Webhook], error) {
			return appHookResult(h.tokens.AppSetWebhookState(ctx, admission(ctx), in.ID, in.Body.ExpectedRevision, cmd.state))
		})
	}
	huma.Register(api, op("listAppWebhookDeliveries", "GET", item+"/deliveries", "Read recent delivery outcomes"), func(ctx context.Context, in *appWebhookHistory) (*appHookOutput[WebhookHistory], error) {
		return appHistory(h.tokens.AppDeliveries(ctx, admission(ctx), in.ID, in.Cursor))
	})
	huma.Register(api, op("retryAppWebhookDelivery", "POST", item+"/deliveries/{delivery_id}/retry", "Retry a failed or expired delivery"), func(ctx context.Context, in *appWebhookRetry) (*appHookOutput[WebhookHistory], error) {
		return appHistory(h.tokens.AppRetryDelivery(ctx, admission(ctx), in.ID, in.Delivery))
	})
}
