package integrations

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/integrations"
)

type Webhook module.Webhook
type WebhookCommand module.WebhookCommand
type WebhookDelivery module.Delivery
type CaptureWarning module.CaptureWarning
type WebhookDeliveries struct {
	NextCursor     string            `json:"next_cursor" doc:"The cursor of the next page; empty on the last"`
	Items          []WebhookDelivery `json:"items"`
	CaptureWarning *CaptureWarning   `json:"capture_warning"`
}

// Huma does not support nullable tags on object references.
func (WebhookDeliveries) TransformSchema(_ huma.Registry, schema *huma.Schema) *huma.Schema {
	warning := schema.Properties["capture_warning"]
	schema.Properties["capture_warning"] = &huma.Schema{AnyOf: []*huma.Schema{warning, {Type: "null"}}}
	return schema
}

// WebhookRevision is the body of the writes that change only a webhook's state.
type WebhookRevision struct {
	ExpectedRevision int64 `json:"expected_revision" minimum:"1"`
}
type WebhookTest struct {
	EventID uuid.UUID `json:"event_id" doc:"A new UUID v4: the event ID of the test notification; repeating it queues nothing more"`
}

// Each input names its path parameters itself: an embedded struct of an unexported type cannot be set.
type webhookPath struct {
	Integration uuid.UUID `path:"integration_id"`
	ID          uuid.UUID `path:"webhook_id"`
}
type webhookCommandInput struct {
	Integration uuid.UUID `path:"integration_id"`
	ID          uuid.UUID `path:"webhook_id"`
	Body        WebhookCommand
}
type webhookStateInput struct {
	Integration uuid.UUID `path:"integration_id"`
	ID          uuid.UUID `path:"webhook_id"`
	Body        WebhookRevision
}
type webhookDeliveriesInput struct {
	Integration uuid.UUID `path:"integration_id"`
	ID          uuid.UUID `path:"webhook_id"`
	Cursor      string    `query:"cursor" maxLength:"256"`
}
type webhookTestInput struct {
	Integration uuid.UUID `path:"integration_id"`
	ID          uuid.UUID `path:"webhook_id"`
	Body        WebhookTest
}
type webhookDeliveryInput struct {
	Integration uuid.UUID `path:"integration_id"`
	ID          uuid.UUID `path:"webhook_id"`
	DeliveryID  uuid.UUID `path:"delivery_id"`
}

func (h *Handler) registerWebhooks(api huma.API) {
	base := "/api/v1/integrations/{integration_id}/webhooks/{webhook_id}"
	huma.Register(api, operation("commandWebhook", "PUT", base, "Create a webhook of an integration (expected revision 0) or change it at its expected revision"), h.commandWebhook)
	huma.Register(api, operation("getWebhook", "GET", base, "Read a webhook, also after an interrupted create"), h.getWebhook)
	// The state writes take only the revision: pausing and removing can only take a grant back.
	huma.Register(api, operation("pauseWebhook", "POST", base+"/pause", "Pause a webhook at its expected revision; what it had queued is not sent"), h.pauseWebhook)
	huma.Register(api, operation("resumeWebhook", "POST", base+"/resume", "Resume a paused webhook at its expected revision, with its recorded destination and topics"), h.resumeWebhook)
	huma.Register(api, operation("removeWebhook", "POST", base+"/remove", "Remove a webhook at its expected revision; its sealed destination is cleared"), h.removeWebhook)
	huma.Register(api, operation("listWebhookDeliveries", "GET", base+"/deliveries", "Read sanitized delivery records, newest first"), h.webhookDeliveries)
	huma.Register(api, operation("testWebhook", "POST", base+"/test", "Queue a signed test notification with a stable event ID"), h.testWebhook)
	huma.Register(api, operation("retryWebhookDelivery", "POST", base+"/deliveries/{delivery_id}/retry", "Start another round for a failed or expired delivery, with the same event ID and body"), h.retryWebhookDelivery)
	huma.Register(api, operation("runWebhookDelivery", "POST", base+"/deliveries/{delivery_id}/deliver", "Make a waiting delivery due now, without changing its identity"), h.runWebhookDelivery)
}

func (h *Handler) commandWebhook(ctx context.Context, in *webhookCommandInput) (*output[Webhook], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	r, e := h.service.CommandWebhook(ctx, a.UserID, a.StoreID, in.Integration, in.ID, module.WebhookCommand(in.Body))
	if e != nil {
		return nil, mapError(e)
	}
	return data(Webhook(r)), nil
}

func (h *Handler) getWebhook(ctx context.Context, in *webhookPath) (*output[Webhook], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	r, e := h.service.Webhook(ctx, a.UserID, a.StoreID, in.Integration, in.ID)
	if e != nil {
		return nil, mapError(e)
	}
	return data(Webhook(r)), nil
}

func (h *Handler) pauseWebhook(ctx context.Context, in *webhookStateInput) (*output[Webhook], error) {
	return h.webhookState(ctx, in, "paused")
}
func (h *Handler) resumeWebhook(ctx context.Context, in *webhookStateInput) (*output[Webhook], error) {
	return h.webhookState(ctx, in, "active")
}
func (h *Handler) removeWebhook(ctx context.Context, in *webhookStateInput) (*output[Webhook], error) {
	return h.webhookState(ctx, in, "removed")
}
func (h *Handler) webhookState(ctx context.Context, in *webhookStateInput, state string) (*output[Webhook], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	r, e := h.service.SetWebhookState(ctx, a.UserID, a.StoreID, in.Integration, in.ID, in.Body.ExpectedRevision, state)
	if e != nil {
		return nil, mapError(e)
	}
	return data(Webhook(r)), nil
}

func deliveries(r module.Deliveries) WebhookDeliveries {
	out := WebhookDeliveries{NextCursor: r.NextCursor, Items: make([]WebhookDelivery, 0, len(r.Items))}
	for _, item := range r.Items {
		out.Items = append(out.Items, WebhookDelivery(item))
	}
	if r.CaptureWarning != nil {
		v := CaptureWarning(*r.CaptureWarning)
		out.CaptureWarning = &v
	}
	return out
}

func (h *Handler) webhookDeliveries(ctx context.Context, in *webhookDeliveriesInput) (*output[WebhookDeliveries], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	r, e := h.service.WebhookDeliveries(ctx, a.UserID, a.StoreID, in.Integration, in.ID, in.Cursor)
	if e != nil {
		return nil, mapError(e)
	}
	return data(deliveries(r)), nil
}

func (h *Handler) testWebhook(ctx context.Context, in *webhookTestInput) (*output[WebhookDeliveries], error) {
	return h.webhookAction(ctx, webhookPath{in.Integration, in.ID}, in.Body.EventID, "test")
}
func (h *Handler) retryWebhookDelivery(ctx context.Context, in *webhookDeliveryInput) (*output[WebhookDeliveries], error) {
	return h.webhookAction(ctx, webhookPath{in.Integration, in.ID}, in.DeliveryID, "retry")
}
func (h *Handler) runWebhookDelivery(ctx context.Context, in *webhookDeliveryInput) (*output[WebhookDeliveries], error) {
	return h.webhookAction(ctx, webhookPath{in.Integration, in.ID}, in.DeliveryID, "deliver")
}
func (h *Handler) webhookAction(ctx context.Context, path webhookPath, key uuid.UUID, action string) (*output[WebhookDeliveries], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	r, e := h.service.WebhookDeliveryAction(ctx, a.UserID, a.StoreID, path.Integration, path.ID, key, action)
	if e != nil {
		return nil, mapError(e)
	}
	return data(deliveries(r)), nil
}
