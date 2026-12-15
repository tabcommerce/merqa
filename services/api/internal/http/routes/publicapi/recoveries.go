package publicapi

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/modules/recovery"
	platformhttp "tabcommerce.io/platform/http"
)

// WithRecoveries wires the store's abandoned checkout recovery service for the recoveries scopes.
func (h *Handler) WithRecoveries(r *recovery.Service) *Handler {
	h.recoveries = r
	return h
}

func (h *Handler) registerRecoveries(api huma.API) {
	huma.Register(api, h.operation("integrationListRecoveries", "GET", "/recoveries", "recoveries.read", "List abandoned checkouts"), h.listRecoveries)
	huma.Register(api, h.operation("integrationGetRecovery", "GET", "/recoveries/{recovery_id}", "recoveries.read", "Read an abandoned checkout"), h.getRecovery)
	huma.Register(api, h.operation("integrationIssueRecoveryLink", "POST", "/recoveries/{recovery_id}/link", "recoveries.write", "Issue a storefront recovery link for an abandoned checkout"), h.issueRecoveryLink)
}

type listRecoveriesInput struct {
	Page    int    `query:"page" default:"1" minimum:"1" maximum:"1000"`
	PerPage int    `query:"per_page" default:"25" minimum:"1" maximum:"100"`
	Q       string `query:"q" maxLength:"200"`
	State   string `query:"state" enum:"active,abandoned,restoring,interrupted,restored,converted,dismissed,expired"`
}
type listRecoveriesOutput struct {
	Body platformhttp.Envelope[recovery.Page]
}
type recoveryPath struct {
	ID int64 `path:"recovery_id" minimum:"1"`
}
type recoveryOutput struct {
	Body platformhttp.Envelope[recovery.Entry]
}
type issueRecoveryLinkInput struct {
	ID   int64 `path:"recovery_id" minimum:"1"`
	Body struct {
		ExpectedVersion string `json:"expected_version" minLength:"1" maxLength:"64"`
	}
}
type recoveryLinkOutput struct {
	Body platformhttp.Envelope[recovery.Link]
}

func (h *Handler) listRecoveries(ctx context.Context, in *listRecoveriesInput) (*listRecoveriesOutput, error) {
	if h.recoveries == nil {
		return nil, platformhttp.NewHumaError(503, "recoveries_unavailable", "abandoned checkout recoveries are not available on this platform")
	}
	page, err := h.recoveries.List(ctx, admission(ctx).StoreID, recovery.Query{
		Page:    in.Page,
		PerPage: in.PerPage,
		Q:       in.Q,
		State:   in.State,
	})
	if err != nil {
		return nil, mapError(err)
	}
	if page.Items == nil {
		page.Items = []recovery.Entry{}
	}
	return &listRecoveriesOutput{Body: platformhttp.Data(page)}, nil
}

func (h *Handler) getRecovery(ctx context.Context, in *recoveryPath) (*recoveryOutput, error) {
	if h.recoveries == nil {
		return nil, platformhttp.NewHumaError(503, "recoveries_unavailable", "abandoned checkout recoveries are not available on this platform")
	}
	entry, err := h.recoveries.Get(ctx, admission(ctx).StoreID, in.ID)
	if err != nil {
		return nil, mapError(err)
	}
	return &recoveryOutput{Body: platformhttp.Data(entry)}, nil
}

func (h *Handler) issueRecoveryLink(ctx context.Context, in *issueRecoveryLinkInput) (*recoveryLinkOutput, error) {
	if h.recoveries == nil {
		return nil, platformhttp.NewHumaError(503, "recoveries_unavailable", "abandoned checkout recoveries are not available on this platform")
	}
	link, err := h.recoveries.Issue(ctx, actor(ctx), recovery.Mutation{
		ID:              in.ID,
		ExpectedVersion: in.Body.ExpectedVersion,
	})
	if err != nil {
		if errors.Is(err, recovery.ErrLink) {
			return nil, platformhttp.NewHumaError(503, "recovery_link_unverified", err.Error())
		}
		return nil, mapError(err)
	}
	return &recoveryLinkOutput{Body: platformhttp.Data(link)}, nil
}
