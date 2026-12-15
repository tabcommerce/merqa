package customers

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/customers"
	platformhttp "tabcommerce.io/platform/http"
)

func (h *Handler) registerWorkspace(api huma.API) {
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: []string{"customers"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}
	}
	huma.Register(api, op("queryCustomerWorkspace", "GET", "/api/v1/customers/workspace", "Query live customer segments"), h.workspace)
	huma.Register(api, op("getCustomerSegments", "GET", "/api/v1/customers/segments", "Read saved customer segments"), h.segments)
	huma.Register(api, op("saveCustomerSegments", "PUT", "/api/v1/customers/segments", "Save versioned customer segments"), h.saveSegments)
	huma.Register(api, op("getCustomerProfile", "GET", "/api/v1/customers/{customer_id}/profile", "Read current profile and native email consent"), h.profile)
	huma.Register(api, op("saveCustomerProfile", "PUT", "/api/v1/customers/{customer_id}/profile", "Edit current customer profile without rewriting orders"), h.saveProfile)
	huma.Register(api, op("bulkTagCustomers", "POST", "/api/v1/customers/bulk-tags", "Apply tags with per-customer version checks"), h.bulkTags)
	huma.Register(api, op("exportCustomers", "POST", "/api/v1/customers/export", "Export up to 100 explicit customers as CSV"), h.export)
}
func (h *Handler) workspace(ctx context.Context, in *workspaceInput) (*workspaceOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.customers.Workspace(ctx, store, customers.WorkspaceQuery{OrderBy: in.OrderBy, Order: in.Order, Page: in.Page, PerPage: in.PerPage, CustomerFilters: customers.CustomerFilters{Q: in.Q, Country: in.Country, Registered: in.Registered, Consent: in.Consent, Tag: in.Tag, MinOrders: in.MinOrders, MinSpent: in.MinSpent, LastOrderBefore: in.LastOrderBefore}})
	if err != nil {
		return nil, mapError(err)
	}
	return &workspaceOutput{Body: platformhttp.Data(CustomerWorkspaceResult(out))}, nil
}
func (h *Handler) profile(ctx context.Context, in *idPath) (*profileOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	email, ok := h.customers.Email(in.ID)
	if !ok {
		return nil, mapError(customers.ErrNotFound)
	}
	out, err := h.customers.Profile(ctx, store, email)
	if err != nil {
		return nil, mapError(err)
	}
	return &profileOutput{Body: platformhttp.Data(CustomerProfile(out))}, nil
}
func (h *Handler) saveProfile(ctx context.Context, in *profileInput) (*profileOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	email, ok := h.customers.Email(in.ID)
	if !ok {
		return nil, mapError(customers.ErrNotFound)
	}
	out, err := h.customers.SaveProfile(ctx, actor, email, customers.ProfileInput(in.Body))
	if err != nil {
		return nil, mapError(err)
	}
	return &profileOutput{Body: platformhttp.Data(CustomerProfile(out))}, nil
}
func (h *Handler) segments(ctx context.Context, _ *struct{}) (*segmentsOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.customers.Segments(ctx, store)
	if err != nil {
		return nil, mapError(err)
	}
	return &segmentsOutput{Body: platformhttp.Data(CustomerSegments(out))}, nil
}
func (h *Handler) saveSegments(ctx context.Context, in *segmentsInput) (*segmentsOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.customers.SaveSegments(ctx, actor, customers.SegmentsInput(in.Body))
	if err != nil {
		return nil, mapError(err)
	}
	return &segmentsOutput{Body: platformhttp.Data(CustomerSegments(out))}, nil
}
func (h *Handler) bulkTags(ctx context.Context, in *bulkTagsInput) (*bulkTagsOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.customers.BulkTags(ctx, actor, customers.BulkTagsInput(in.Body))
	if err != nil {
		return nil, mapError(err)
	}
	return &bulkTagsOutput{Body: platformhttp.Data(CustomerBulkTagsResult(out))}, nil
}
func (h *Handler) export(ctx context.Context, in *exportInput) (*exportOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.customers.Export(ctx, store, customers.ExportInput(in.Body))
	if err != nil {
		return nil, mapError(err)
	}
	return &exportOutput{Body: platformhttp.Data(CustomerExport(out))}, nil
}
