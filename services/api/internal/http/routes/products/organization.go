package products

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/products"
	platformhttp "tabcommerce.io/platform/http"
)

type ProductCollection products.ProductCollection
type collectionsOutput struct {
	Body platformhttp.Envelope[[]ProductCollection]
}
type collectionOutput struct {
	Body platformhttp.Envelope[ProductCollection]
}
type collectionInput struct {
	ID           int64 `path:"product_id" minimum:"1"`
	CollectionID int64 `path:"collection_id" minimum:"1"`
	Body         struct {
		ExpectedVersion string `json:"expected_version" minLength:"1" maxLength:"64"`
		Included        bool   `json:"included"`
	}
}

func (h *Handler) registerOrganization(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "setProductCollectionBatch", Method: "POST", Path: "/api/v1/products/bulk-collection", Summary: "Change selected products in a manual collection", Tags: []string{"products"}, Errors: []int{404, 409, 422}}, h.setCollectionBatch)
	huma.Register(api, huma.Operation{OperationID: "listProductCollections", Method: "GET", Path: "/api/v1/products/{product_id}/collections", Summary: "Read product collection memberships", Tags: []string{"products"}}, h.collections)
	huma.Register(api, huma.Operation{OperationID: "setProductCollection", Method: "PUT", Path: "/api/v1/products/{product_id}/collections/{collection_id}", Summary: "Change one manual collection membership", Tags: []string{"products"}, Errors: []int{404, 409, 422}}, h.setCollection)
}
func (h *Handler) collections(ctx context.Context, in *idPath) (*collectionsOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := h.products.Collections(ctx, store, in.ID)
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]ProductCollection, 0, len(rows))
	for _, r := range rows {
		out = append(out, ProductCollection(r))
	}
	return &collectionsOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) setCollection(ctx context.Context, in *collectionInput) (*collectionOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	row, err := h.products.SetCollection(ctx, actor, in.ID, in.CollectionID, in.Body.ExpectedVersion, in.Body.Included)
	if err != nil {
		return nil, mapError(err)
	}
	return &collectionOutput{Body: platformhttp.Data(ProductCollection(row))}, nil
}

type collectionBatchInput struct{ Body products.CollectionBatch }
type collectionBatchOutput struct {
	Body platformhttp.Envelope[products.CollectionBatchResult]
}

func (h *Handler) setCollectionBatch(ctx context.Context, in *collectionBatchInput) (*collectionBatchOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.products.SetCollectionBatch(ctx, actor, in.Body)
	if err != nil {
		return nil, mapError(err)
	}
	return &collectionBatchOutput{Body: platformhttp.Data(result)}, nil
}
