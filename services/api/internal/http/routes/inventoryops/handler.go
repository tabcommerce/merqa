// Package inventoryops exposes native stock documents and reconciled mutation receipts.
package inventoryops

import (
	"context"
	"errors"
	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	module "tabcommerce.io/api/internal/modules/inventoryops"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ service *module.Service }

func NewHandler(s *module.Service) *Handler { return &Handler{s} }

type InventoryLocations module.Locations
type InventoryStock module.Stock
type InventoryDocuments module.Documents
type InventoryDocument module.StockDocument
type InventoryReceipt module.Receipt
type InventoryMutation module.Mutation

// InventoryLocationRank is the complete order of the active named locations.
type InventoryLocationRank struct {
	IDs             []int64 `json:"ids" minItems:"1" maxItems:"500" uniqueItems:"true" doc:"Every active named location once, first is preferred"`
	ExpectedVersion string  `json:"expected_version" minLength:"1" maxLength:"64" doc:"The locations list version"`
}
type output[T any] struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[T]
}

func answer[T any](data T, err error) (*output[T], error) {
	if err != nil {
		var e *adminerr.Error
		if errors.As(err, &e) && e.Status == 409 {
			return nil, platformhttp.NewHumaError(409, "inventory_conflict", e.Message)
		}
		return nil, wooerr.Map(err)
	}
	return &output[T]{"private, no-store", platformhttp.Data(data)}, nil
}

type emptyInput struct{}
type idInput struct {
	ID int64 `path:"id" minimum:"1"`
}
type listInput struct {
	Kind   string `query:"kind" enum:"purchase,transfer" default:"purchase"`
	Before int64  `query:"before" minimum:"0"`
}
type receiptInput struct {
	Key string `path:"request_id" format:"uuid"`
}
type requestInput struct {
	Target int64  `path:"target_id" minimum:"0"`
	Key    string `path:"request_id" format:"uuid"`
}
type rankInput struct {
	Body InventoryLocationRank
}
type applyInput struct {
	Target int64  `path:"target_id" minimum:"0"`
	Key    string `path:"request_id" format:"uuid"`
	Body   InventoryMutation
}

func (h *Handler) Register(api huma.API) {
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/inventory-operations" + path, Summary: summary, Tags: []string{"inventory"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}
	}
	huma.Register(api, op("listInventoryLocations", "GET", "/locations", "List native stock locations"), h.locations)
	// Ranking is a location administration write (settings.manage, like location.save).
	huma.Register(api, op("rankInventoryLocations", "POST", "/locations/rank", "Save the order routing uses for active locations"), h.rank)
	huma.Register(api, op("getInventoryStock", "GET", "/stock/{id}", "Read native stock allocation and latest movements"), h.stock)
	huma.Register(api, op("listInventoryDocuments", "GET", "/documents", "List purchase orders or transfers"), h.documents)
	huma.Register(api, op("getInventoryDocument", "GET", "/documents/{id}", "Read inventory document progress"), h.document)
	huma.Register(api, op("getInventoryReceipt", "GET", "/requests/{request_id}", "Reconcile an interrupted stock mutation"), h.receipt)
	for _, action := range []struct{ Path, ID string }{{"location.save", "Location"}, {"stock.allocate", "Allocation"}, {"stock.count", "Count"}, {"document.create", "Document"}, {"document.transition", "Transition"}} {
		path := "/" + action.Path + "/{target_id}/requests/{request_id}"
		huma.Register(api, op("prepareInventory"+action.ID, "POST", path+"/prepare", "Prepare a five-minute inventory request"), h.prepare(action.Path))
		huma.Register(api, op("applyInventory"+action.ID, "POST", path+"/apply", "Apply a prepared inventory request exactly once"), h.apply(action.Path))
	}
}
func (h *Handler) locations(ctx context.Context, _ *emptyInput) (*output[InventoryLocations], error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	var out InventoryLocations
	err = h.service.Read(ctx, store, "locations", struct{}{}, &out)
	return answer(out, err)
}
func (h *Handler) rank(ctx context.Context, in *rankInput) (*output[InventoryLocations], error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Rank(ctx, actor, module.LocationRank{IDs: in.Body.IDs, ExpectedVersion: in.Body.ExpectedVersion})
	if errors.Is(err, module.ErrRank) {
		return nil, platformhttp.NewHumaError(422, "invalid_location_rank", err.Error(), platformhttp.ErrorDetail{Field: "body.ids", Message: err.Error()})
	}
	return answer(InventoryLocations(out), err)
}
func (h *Handler) stock(ctx context.Context, in *idInput) (*output[InventoryStock], error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	var out InventoryStock
	err = h.service.Read(ctx, store, "stock", struct {
		ID int64 `json:"id"`
	}{in.ID}, &out)
	return answer(out, err)
}
func (h *Handler) documents(ctx context.Context, in *listInput) (*output[InventoryDocuments], error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	var out InventoryDocuments
	err = h.service.Read(ctx, store, "documents", struct {
		Kind   string `json:"kind"`
		Before int64  `json:"before"`
	}{in.Kind, in.Before}, &out)
	return answer(out, err)
}
func (h *Handler) document(ctx context.Context, in *idInput) (*output[InventoryDocument], error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	var out InventoryDocument
	err = h.service.Read(ctx, store, "document", struct {
		ID int64 `json:"id"`
	}{in.ID}, &out)
	return answer(out, err)
}
func (h *Handler) receipt(ctx context.Context, in *receiptInput) (*output[InventoryReceipt], error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	var out InventoryReceipt
	err = h.service.Read(ctx, store, "receipt", struct {
		Key string `json:"request_id"`
	}{in.Key}, &out)
	return answer(out, err)
}
func (h *Handler) prepare(action string) func(context.Context, *requestInput) (*output[InventoryReceipt], error) {
	return func(ctx context.Context, in *requestInput) (*output[InventoryReceipt], error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		out, err := h.service.Request(ctx, actor, "prepare", action, in.Target, in.Key, nil)
		return answer(InventoryReceipt(out), err)
	}
}
func (h *Handler) apply(action string) func(context.Context, *applyInput) (*output[InventoryReceipt], error) {
	return func(ctx context.Context, in *applyInput) (*output[InventoryReceipt], error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		body := module.Mutation(in.Body)
		out, err := h.service.Request(ctx, actor, "apply", action, in.Target, in.Key, &body)
		return answer(InventoryReceipt(out), err)
	}
}
