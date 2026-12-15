// Package integrations is the owner's management surface for integrations (public-admin-api.md
// "Integrations", application-events.md): each has a name, scopes, one key and any number of webhooks.
package integrations

import (
	"context"
	"errors"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/integrations"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ service *module.Service }

func NewHandler(s *module.Service) *Handler { return &Handler{service: s} }

const noStore = "private, no-store"

type output[T any] struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[T]
}

func data[T any](v T) *output[T] {
	return &output[T]{CacheControl: noStore, Body: platformhttp.Data(v)}
}

// Integration is an integration as its owner manages it. Its key is not part of it: the key is returned
// once, by create and rotate.
type Integration struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	Status     string     `json:"status" enum:"active,expired,revoked" doc:"expired: the key is refused until it is rotated; revoked: final"`
	Revision   int64      `json:"revision" doc:"Changes with the name, scopes, key and revocation; the expected_revision of the next write"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	Webhooks   []Webhook  `json:"webhooks" doc:"The webhooks that are not removed, newest first"`
}

// IntegrationKey is an integration with its key, in the only responses that carry one.
type IntegrationKey struct {
	StoreID     uuid.UUID   `json:"store_id" doc:"The store that issued the key"`
	Integration Integration `json:"integration"`
	Token       string      `json:"token" doc:"The key (mq_api_…), shown once: it is stored only as a digest"`
}
type IntegrationCreate module.CreateRequest
type IntegrationUpdate module.UpdateRequest
type IntegrationRotate module.RotateRequest

// Request is one sanitized receipt of a public API request.
type Request module.Request
type IntegrationTopic module.Topic
type IntegrationCatalog struct {
	Scopes            []string           `json:"scopes" doc:"Every scope an integration may hold"`
	Topics            []IntegrationTopic `json:"topics" doc:"Every topic a webhook may receive, with the scope the integration must hold for it"`
	MaxIntegrations   int                `json:"max_integrations" doc:"Integrations that are neither revoked nor expired, per store"`
	MaxActiveWebhooks int                `json:"max_active_webhooks"`
	MaxLifetimeDays   int                `json:"max_lifetime_days" doc:"The furthest a key's expiry may be set from now"`
}

func integration(c module.Credential, hooks []module.Webhook) Integration {
	out := Integration{ID: c.ID, Name: c.Name, Scopes: c.Scopes, Status: c.Status, Revision: c.Revision, CreatedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt, RevokedAt: c.RevokedAt, LastUsedAt: c.LastUsedAt, Webhooks: make([]Webhook, 0, len(hooks))}
	for _, w := range hooks {
		out.Webhooks = append(out.Webhooks, Webhook(w))
	}
	return out
}

type integrationPath struct {
	ID uuid.UUID `path:"integration_id"`
}
type createIntegrationInput struct{ Body IntegrationCreate }
type updateIntegrationInput struct {
	ID   uuid.UUID `path:"integration_id"`
	Body IntegrationUpdate
}
type rotateIntegrationInput struct {
	ID   uuid.UUID `path:"integration_id"`
	Body IntegrationRotate
}

var problems = []int{401, 403, 404, 409, 422, 503}

func operation(id, method, path, summary string) huma.Operation {
	return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: []string{"integrations"}, Errors: problems}
}

func (h *Handler) Register(api huma.API) {
	h.registerWebhooks(api)
	h.service.RegisterKlaviyo(api)
	base := "/api/v1/integrations"
	huma.Register(api, operation("getIntegrationCatalog", "GET", "/api/v1/integration-catalog", "The scopes an integration may hold and the topics its webhooks may receive"), h.catalog)
	create := operation("createIntegration", "POST", base, "Create an integration; its key is shown once")
	create.DefaultStatus = 201
	huma.Register(api, create, h.create)
	huma.Register(api, operation("listIntegrations", "GET", base, "List integrations with their webhooks, without keys"), h.list)
	huma.Register(api, operation("getIntegration", "GET", base+"/{integration_id}", "Read an integration, also after an interrupted create"), h.get)
	huma.Register(api, operation("updateIntegration", "PUT", base+"/{integration_id}", "Change an integration's name and scopes at an expected revision"), h.update)
	huma.Register(api, operation("rotateIntegration", "POST", base+"/{integration_id}/rotate", "Replace an integration's key at an expected revision; the earlier key is refused at once and the new one is shown once"), h.rotate)
	huma.Register(api, operation("revokeIntegration", "POST", base+"/{integration_id}/revoke", "Revoke an integration for good: its key is refused and its webhooks are removed"), h.revoke)
	remove := operation("deleteIntegration", "DELETE", base+"/{integration_id}", "Delete a revoked or expired integration from the list; its audit events and request receipts remain")
	remove.DefaultStatus = 204
	huma.Register(api, remove, h.delete)
	huma.Register(api, operation("listIntegrationRequests", "GET", "/api/v1/integration-requests", "Latest 100 sanitized public API request outcomes"), h.requests)
}

func (h *Handler) catalog(ctx context.Context, _ *struct{}) (*output[IntegrationCatalog], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	c, e := h.service.Catalog(ctx, a.UserID, a.StoreID)
	if e != nil {
		return nil, mapError(e)
	}
	out := IntegrationCatalog{Scopes: c.Scopes, Topics: make([]IntegrationTopic, 0, len(c.Topics)), MaxIntegrations: c.MaxIntegrations, MaxActiveWebhooks: c.MaxActiveWebhooks, MaxLifetimeDays: c.MaxLifetimeDays}
	for _, t := range c.Topics {
		out.Topics = append(out.Topics, IntegrationTopic(t))
	}
	return data(out), nil
}

func (h *Handler) create(ctx context.Context, in *createIntegrationInput) (*output[IntegrationKey], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	r, e := h.service.Create(ctx, a.UserID, a.StoreID, module.CreateRequest(in.Body))
	if e != nil {
		return nil, mapError(e)
	}
	return data(IntegrationKey{StoreID: r.Credential.StoreID, Integration: integration(r.Credential, nil), Token: r.Token}), nil
}

func (h *Handler) list(ctx context.Context, _ *struct{}) (*output[[]Integration], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	rows, e := h.service.Integrations(ctx, a.UserID, a.StoreID)
	if e != nil {
		return nil, mapError(e)
	}
	out := make([]Integration, 0, len(rows))
	for _, r := range rows {
		out = append(out, integration(r.Credential, r.Webhooks))
	}
	return data(out), nil
}

func (h *Handler) read(ctx context.Context, id uuid.UUID) (*output[Integration], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	r, e := h.service.Integration(ctx, a.UserID, a.StoreID, id)
	if e != nil {
		return nil, mapError(e)
	}
	return data(integration(r.Credential, r.Webhooks)), nil
}

func (h *Handler) get(ctx context.Context, in *integrationPath) (*output[Integration], error) {
	return h.read(ctx, in.ID)
}

func (h *Handler) update(ctx context.Context, in *updateIntegrationInput) (*output[Integration], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	if _, e = h.service.Update(ctx, a.UserID, a.StoreID, in.ID, module.UpdateRequest(in.Body)); e != nil {
		return nil, mapError(e)
	}
	return h.read(ctx, in.ID)
}

func (h *Handler) rotate(ctx context.Context, in *rotateIntegrationInput) (*output[IntegrationKey], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	r, e := h.service.Rotate(ctx, a.UserID, a.StoreID, in.ID, module.RotateRequest(in.Body))
	if e != nil {
		return nil, mapError(e)
	}
	return data(IntegrationKey{StoreID: r.Credential.StoreID, Integration: integration(r.Credential, r.Webhooks), Token: r.Token}), nil
}

func (h *Handler) revoke(ctx context.Context, in *integrationPath) (*output[Integration], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	if e = h.service.Revoke(ctx, a.UserID, a.StoreID, in.ID); e != nil {
		return nil, mapError(e)
	}
	return h.read(ctx, in.ID)
}

func (h *Handler) delete(ctx context.Context, in *integrationPath) (*struct{}, error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	if e = h.service.Delete(ctx, a.UserID, a.StoreID, in.ID); e != nil {
		return nil, mapError(e)
	}
	return nil, nil
}

func (h *Handler) requests(ctx context.Context, _ *struct{}) (*output[[]Request], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	rows, e := h.service.Requests(ctx, a.UserID, a.StoreID)
	if e != nil {
		return nil, mapError(e)
	}
	out := make([]Request, 0, len(rows))
	for _, r := range rows {
		out = append(out, Request(r))
	}
	return data(out), nil
}

func mapError(e error) error {
	switch {
	case errors.Is(e, module.ErrConflict):
		return platformhttp.NewHumaError(409, "integration_conflict", e.Error())
	case errors.Is(e, module.ErrWebhookConflict):
		return platformhttp.NewHumaError(409, "webhook_conflict", e.Error())
	case errors.Is(e, module.ErrWebhookNotFound):
		return platformhttp.NewHumaError(404, "webhook_not_found", e.Error())
	case errors.Is(e, module.ErrScope):
		return platformhttp.NewHumaError(422, "application_scope", e.Error())
	case errors.Is(e, module.ErrForbidden):
		return platformhttp.NewHumaError(403, "owner_required", e.Error())
	case errors.Is(e, module.ErrInvalid):
		return platformhttp.NewHumaError(422, "invalid_credential_request", e.Error())
	case errors.Is(e, module.ErrExists):
		return platformhttp.NewHumaError(409, "credential_exists", e.Error())
	case errors.Is(e, module.ErrActive):
		return platformhttp.NewHumaError(409, "credential_active", e.Error())
	case errors.Is(e, module.ErrInUse):
		return platformhttp.NewHumaError(409, "credential_in_use", e.Error())
	case errors.Is(e, module.ErrNotFound):
		return platformhttp.NewHumaError(404, "credential_not_found", e.Error())
	}
	return e
}
