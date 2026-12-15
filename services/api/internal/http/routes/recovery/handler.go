// Package recovery exposes the authorized native checkout recovery workspace.
package recovery

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	module "tabcommerce.io/api/internal/modules/recovery"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ service *module.Service }

func NewHandler(s *module.Service) *Handler { return &Handler{service: s} }

type RecoveryEntry module.Entry
type RecoveryLink module.Link
type RecoveryPage struct {
	Items   []RecoveryEntry `json:"items"`
	Total   int             `json:"total"`
	Page    int             `json:"page"`
	PerPage int             `json:"per_page"`
}
type listInput struct {
	Page    int    `query:"page" default:"1" minimum:"1" maximum:"10000"`
	PerPage int    `query:"per_page" default:"25" minimum:"1" maximum:"50"`
	Q       string `query:"q" maxLength:"200"`
	State   string `query:"state" default:"all" enum:"all,active,abandoned,restoring,interrupted,restored,converted,dismissed,expired"`
}
type pathInput struct {
	ID int64 `path:"recovery_id" minimum:"1"`
}
type changeInput struct {
	ID   int64 `path:"recovery_id" minimum:"1"`
	Body struct {
		ExpectedVersion string `json:"expected_version" minLength:"1" maxLength:"64"`
	}
}
type listOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[RecoveryPage]
}
type detailOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[RecoveryEntry]
}
type linkOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[RecoveryLink]
}

func (h *Handler) Register(api huma.API) {
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/recoveries" + path, Summary: summary, Tags: []string{"orders"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}
	}
	huma.Register(api, op("listCheckoutRecoveries", "GET", "", "List native abandoned checkout records"), h.list)
	huma.Register(api, op("getCheckoutRecovery", "GET", "/{recovery_id}", "Read checkout recovery and current consent"), h.get)
	huma.Register(api, op("issueCheckoutRecoveryLink", "POST", "/{recovery_id}/issue-link", "Issue or rotate a recovery link; shown once"), h.issue)
	huma.Register(api, op("revokeCheckoutRecoveryLink", "POST", "/{recovery_id}/revoke-link", "Revoke a recovery link at its reviewed version"), h.change("revoke-link"))
	huma.Register(api, op("dismissCheckoutRecovery", "POST", "/{recovery_id}/dismiss", "Dismiss an abandoned checkout"), h.change("dismiss"))
}
func (h *Handler) list(ctx context.Context, in *listInput) (*listOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.List(ctx, store, module.Query{Page: in.Page, PerPage: in.PerPage, Q: in.Q, State: in.State})
	if err != nil {
		return nil, mapError(err)
	}
	items := make([]RecoveryEntry, 0, len(out.Items))
	for _, v := range out.Items {
		items = append(items, RecoveryEntry(v))
	}
	return &listOutput{CacheControl: "private, no-store", Body: platformhttp.Data(RecoveryPage{Items: items, Total: out.Total, Page: out.Page, PerPage: out.PerPage})}, nil
}
func (h *Handler) get(ctx context.Context, in *pathInput) (*detailOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Get(ctx, store, in.ID)
	if err != nil {
		return nil, mapError(err)
	}
	return &detailOutput{CacheControl: "private, no-store", Body: platformhttp.Data(RecoveryEntry(out))}, nil
}
func (h *Handler) issue(ctx context.Context, in *changeInput) (*linkOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Issue(ctx, actor, module.Mutation{ID: in.ID, ExpectedVersion: in.Body.ExpectedVersion})
	if err != nil {
		return nil, mapError(err)
	}
	return &linkOutput{CacheControl: "private, no-store", Body: platformhttp.Data(RecoveryLink(out))}, nil
}
func (h *Handler) change(action string) func(context.Context, *changeInput) (*detailOutput, error) {
	return func(ctx context.Context, in *changeInput) (*detailOutput, error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		out, err := h.service.Change(ctx, actor, action, module.Mutation{ID: in.ID, ExpectedVersion: in.Body.ExpectedVersion})
		if err != nil {
			return nil, mapError(err)
		}
		return &detailOutput{CacheControl: "private, no-store", Body: platformhttp.Data(RecoveryEntry(out))}, nil
	}
}

func mapError(err error) error {
	if errors.Is(err, module.ErrLink) {
		return platformhttp.NewHumaError(503, "recovery_link_unverified", module.ErrLink.Error())
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return platformhttp.NewHumaError(404, "not_found", "Checkout recovery not found.")
	}
	// A stale expected_version is an adminerr.ConflictError, which Map answers as 409 edit_conflict.
	return wooerr.Map(err)
}
