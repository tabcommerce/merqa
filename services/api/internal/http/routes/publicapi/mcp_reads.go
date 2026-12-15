package publicapi

import (
	"context"

	"tabcommerce.io/api/internal/modules/products"
)

type MCPSearchArgs struct {
	Page    int    `json:"page,omitempty" minimum:"1" maximum:"1000" default:"1"`
	PerPage int    `json:"per_page,omitempty" minimum:"1" maximum:"100" default:"25"`
	Q       string `json:"q,omitempty" maxLength:"200" doc:"Search text"`
}

func (q MCPSearchArgs) page() int { return max(1, q.Page) }
func pageSize(n int) int {
	if n == 0 {
		return 25
	}
	return n
}

type productArgs struct {
	ProductID int64 `json:"product_id" minimum:"1"`
}
type orderArgs struct {
	OrderID int64 `json:"order_id" minimum:"1"`
}
type customerArgs struct {
	CustomerID string `json:"customer_id" minLength:"4" maxLength:"400" pattern:"^[A-Za-z0-9_-]+$"`
}
type collectionArgs struct {
	CollectionID int64 `json:"collection_id" minimum:"1"`
}
type discountArgs struct {
	DiscountID int64 `json:"discount_id" minimum:"1"`
}
type productSearch struct {
	MCPSearchArgs
	Lifecycle string `json:"lifecycle,omitempty" enum:"active,draft,archived"`
	IDs       string `json:"ids,omitempty" pattern:"^[1-9][0-9]*(,[1-9][0-9]*)*$" maxLength:"2000" doc:"Comma-separated IDs, up to 100, returned together."`
}
type orderSearch struct {
	UpdatedAfter string `json:"updated_after,omitempty" maxLength:"32" doc:"Exclusive RFC3339 checkpoint, microsecond precision or coarser. Omit page and q."`
	Cursor       string `json:"cursor,omitempty" maxLength:"512" doc:"Continue with the same updated_after, status and per_page."`
	MCPSearchArgs
	Status string `json:"status,omitempty" enum:"pending,processing,on-hold,completed,cancelled,refunded,failed"`
}
type inventorySearch struct {
	MCPSearchArgs
	View string `json:"view,omitempty" enum:"all,tracked,untracked,outofstock,low" default:"all"`
	Sort string `json:"sort,omitempty" enum:"title_asc,title_desc,sku_asc,quantity_asc,quantity_desc" default:"title_asc"`
}
type customerSearch struct {
	Cursor  string `json:"cursor,omitempty" maxLength:"512"`
	PerPage int    `json:"per_page,omitempty" minimum:"1" maximum:"100" default:"25"`
}
type discountSearch struct {
	MCPSearchArgs
	State string `json:"state,omitempty" enum:"active,scheduled,expired,draft"`
}

func (h *Handler) mcpReads(tools map[string]mcpTool) {
	bindTool(tools, "get_shop", "integrationShop", "Read store name, currency, timezone and capabilities.", queryTool, func(ctx context.Context, in struct{}) (any, error) {
		out, err := h.shopFacts(ctx, &in)
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "list_markets", "integrationListMarkets", "List markets, languages and currencies.", queryTool, func(ctx context.Context, in struct{}) (any, error) {
		out, err := h.listMarkets(ctx, &in)
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "list_products", "integrationListProducts", "Search products by text, lifecycle or batch of IDs. Inspect page_info for more.", queryTool, func(ctx context.Context, in productSearch) (any, error) {
		out, err := h.listProducts(ctx, &listProductsInput{Page: in.page(), PerPage: pageSize(in.PerPage), Q: in.Q, Lifecycle: in.Lifecycle, IDs: in.IDs})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "get_product", "integrationGetProduct", "Read a product by ID, including prices, stock and version for edits or publication.", queryTool, func(ctx context.Context, in productArgs) (any, error) {
		out, err := h.products.Get(ctx, admission(ctx).StoreID, in.ProductID)
		if err != nil {
			return nil, mapError(err)
		}
		return productSnapshot(out), nil
	})
	bindTool(tools, "list_variations", "integrationListVariations", "Read variants and the top-level version required for update_variations.", queryTool, func(ctx context.Context, in productArgs) (any, error) {
		rows, err := h.products.Variations(ctx, admission(ctx).StoreID, in.ProductID)
		if err != nil {
			return nil, mapError(err)
		}
		return map[string]any{"data": rows, "version": products.VariationVersion(rows)}, nil
	})
	bindTool(tools, "list_inventory", "integrationListInventory", "Find stock owners and current quantities. Use view low for restocking.", queryTool, func(ctx context.Context, in inventorySearch) (any, error) {
		if in.View == "" {
			in.View = "all"
		}
		if in.Sort == "" {
			in.Sort = "title_asc"
		}
		out, err := h.inventory(ctx, &inventoryInput{Page: in.page(), PerPage: pageSize(in.PerPage), Q: in.Q, View: in.View, Sort: in.Sort})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "list_collections", "integrationListCollections", "Search store collections.", queryTool, func(ctx context.Context, in MCPSearchArgs) (any, error) {
		out, err := h.collections(ctx, &collectionsInput{Page: in.page(), PerPage: pageSize(in.PerPage), Q: in.Q})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "get_collection", "integrationGetCollection", "Read collection settings and version.", queryTool, func(ctx context.Context, in collectionArgs) (any, error) {
		out, err := h.collection(ctx, &collectionPath{ID: in.CollectionID})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "list_product_collections", "integrationProductCollections", "Read memberships and versions before changing a manual collection.", queryTool, func(ctx context.Context, in productArgs) (any, error) {
		out, err := h.memberships(ctx, &productPath{ID: in.ProductID})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "list_orders", "integrationListOrders", "Search orders by status or text. Contains personal data.", queryTool, func(ctx context.Context, in orderSearch) (any, error) {
		out, err := h.listOrders(ctx, &listOrdersInput{UpdatedAfter: in.UpdatedAfter, Cursor: in.Cursor, Page: in.page(), PerPage: pageSize(in.PerPage), Q: in.Q, Status: in.Status})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "get_order", "integrationGetOrder", "Inspect order lines, totals and fulfillment. Includes personal and shipping information.", queryTool, func(ctx context.Context, in orderArgs) (any, error) {
		out, err := h.getOrder(ctx, &orderPath{ID: in.OrderID})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "list_customers", "integrationListCustomers", "Page through customer profiles by cursor. Contains personal data.", queryTool, func(ctx context.Context, in customerSearch) (any, error) {
		out, err := h.listCustomers(ctx, &listCustomersInput{PerPage: pageSize(in.PerPage), Cursor: in.Cursor})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "get_customer", "integrationGetCustomer", "Read a profile, saved addresses, spending, tags and version. Contains personal data.", queryTool, func(ctx context.Context, in customerArgs) (any, error) {
		out, err := h.getCustomer(ctx, &customerPath{ID: in.CustomerID})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "list_discounts", "integrationListDiscounts", "Search code and automatic discounts by state or text.", queryTool, func(ctx context.Context, in discountSearch) (any, error) {
		out, err := h.listDiscounts(ctx, &discountsInput{Page: in.page(), PerPage: pageSize(in.PerPage), Q: in.Q, State: in.State})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
	bindTool(tools, "get_discount", "integrationGetDiscount", "Read discount rules and usage.", queryTool, func(ctx context.Context, in discountArgs) (any, error) {
		out, err := h.getDiscount(ctx, &discountPath{ID: in.DiscountID})
		if err != nil {
			return nil, err
		}
		return out.Body, nil
	})
}
