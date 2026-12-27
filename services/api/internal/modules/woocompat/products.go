// Package woocompat projects native resources and translates ERP commands.
package woocompat

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/modules/products"
)

type Service struct {
	Products *products.Service
	Orders   *orders.Service
}
type Object map[string]any

func projectProduct(p products.Product, c []products.ProjectedCategory) Object {
	attrs := make([]Object, 0, len(p.Options))
	for i, a := range p.Options {
		values := make([]string, len(a.Values))
		for j, v := range a.Values {
			values[j] = v.Name
		}
		attrs = append(attrs, Object{"id": 0, "name": a.Name, "position": i, "visible": true, "variation": true, "options": values})
	}
	return Object{"attributes": attrs, "id": p.ID, "name": p.Name, "slug": p.Slug, "type": p.Type, "status": p.Status, "sku": p.SKU, "price": p.Price, "regular_price": p.RegularPrice, "sale_price": p.SalePrice, "manage_stock": p.ManageStock, "stock_quantity": p.StockQuantity, "stock_status": p.StockStatus, "categories": c, "date_modified_gmt": p.DateModified, "variations": p.VariationIDs}
}
func projectVariation(v products.Variation) Object {
	attrs := make([]Object, 0, len(v.SelectedOptions))
	for _, a := range v.SelectedOptions {
		attrs = append(attrs, Object{"id": 0, "name": a.Name, "option": a.Value})
	}
	return Object{"id": v.ID, "sku": v.SKU, "status": v.Status, "attributes": attrs, "price": v.Price, "regular_price": v.RegularPrice, "sale_price": v.SalePrice, "manage_stock": v.ManageStock, "stock_quantity": v.StockQuantity, "stock_status": v.StockStatus, "date_modified_gmt": v.DateModified}
}
func (s *Service) Product(ctx context.Context, store uuid.UUID, id int64) (Object, error) {
	p, err := s.Products.Get(ctx, store, id)
	if err != nil {
		return nil, err
	}
	c, err := s.Products.CategoriesField(ctx, store, []int64{id})
	return projectProduct(p, c[id]), err
}
func (s *Service) ProductList(ctx context.Context, store uuid.UUID, page, size int) ([]Object, int, error) {
	rows, meta, err := s.Products.List(ctx, store, products.ListQuery{Page: page, PerPage: size})
	out := []Object{}
	if err != nil || len(rows) == 0 {
		return out, meta.Total, err
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	ps, err := s.Products.BatchRead(ctx, store, ids)
	if err != nil {
		return nil, 0, err
	}
	cs, err := s.Products.CategoriesField(ctx, store, ids)
	if err != nil {
		return nil, 0, err
	}
	for _, p := range ps {
		out = append(out, projectProduct(p, cs[p.ID]))
	}
	return out, meta.Total, nil
}
func (s *Service) VariationList(ctx context.Context, store uuid.UUID, id int64, page, size int) ([]Object, int, error) {
	vs, err := s.Products.Variations(ctx, store, id)
	if err != nil {
		return nil, 0, err
	}
	out := []Object{}
	start := min(len(vs), (page-1)*size)
	for _, v := range vs[start:min(len(vs), start+size)] {
		out = append(out, projectVariation(v))
	}
	return out, len(vs), nil
}

type ProductPatch struct {
	Attributes json.RawMessage `json:"attributes"` // Read-only, ignored on PUT.
	Quantity   *int            `json:"stock_quantity"`
	Regular    *string         `json:"regular_price"`
	Sale       *string         `json:"sale_price"`
}

func (s *Service) WriteProduct(ctx context.Context, a audit.Actor, id, vid int64, p ProductPatch, request uuid.UUID) (Object, error) {
	if vid == 0 {
		if p.Quantity != nil {
			current, err := s.Products.Get(ctx, a.StoreID, id)
			if err != nil {
				return nil, err
			}
			if !current.ManageStock {
				return nil, stockDisabled()
			}
			if _, err = s.Products.SetInventoryWithReceipt(ctx, a, id, 0, quantityOrZero(current.StockQuantity), *p.Quantity, request); err != nil {
				return nil, err
			}
		} else if _, err := s.Products.Update(ctx, a, id, products.ProductInput{RegularPrice: p.Regular, SalePrice: p.Sale}); err != nil {
			return nil, err
		}
		return s.Product(ctx, a.StoreID, id)
	}
	vs, err := s.Products.Variations(ctx, a.StoreID, id)
	if err != nil {
		return nil, err
	}
	for _, v := range vs {
		if v.ID != vid {
			continue
		}
		if p.Quantity != nil {
			if !v.ManageStock && !v.StockManagedByParent {
				return nil, stockDisabled()
			}
			if _, err = s.Products.SetInventoryWithReceipt(ctx, a, id, vid, quantityOrZero(v.StockQuantity), *p.Quantity, request); err != nil {
				return nil, err
			}
			vs, err = s.Products.Variations(ctx, a.StoreID, id)
		} else {
			vs, err = s.Products.UpdateVariations(ctx, a, id, []products.VariationInput{{ID: vid, RegularPrice: p.Regular, SalePrice: p.Sale}})
		}
		if err != nil {
			return nil, err
		}
		for _, u := range vs {
			if u.ID == vid {
				return projectVariation(u), nil
			}
		}
		break
	}
	return nil, products.ErrNotFound
}
func stockDisabled() error {
	return &adminerr.Error{Status: 409, Code: "stock_unmanaged", Message: "This item does not manage its own stock."}
}

func quantityOrZero(q *int) int {
	if q == nil {
		return 0
	}
	return *q
}
