package publicapi

import (
	"context"
	nativeroutes "tabcommerce.io/api/internal/http/routes/discounts"
	"tabcommerce.io/domain/commerce/pricing"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/discounts"
	platformhttp "tabcommerce.io/platform/http"
)

// Discount is the public model of a code or automatic discount (public-admin-api.md "Discounts").
// It is owned by this route family. Customer emails are outside the public API: the coupon's
// allowed-email list is deliberately absent here and from DiscountInput.
type Discount struct {
	ID                 int64                   `json:"id"`
	Version            string                  `json:"version" doc:"Opaque version of the configuration; send it back as expected_version. Redemptions do not change it."`
	Method             string                  `json:"method" enum:"code,automatic"`
	Title              string                  `json:"title"`
	Code               string                  `json:"code" doc:"The code shoppers enter; an internal identifier for an automatic discount"`
	Status             string                  `json:"status" enum:"publish,draft,pending,private,future,trash"`
	State              string                  `json:"state" enum:"draft,expired,used_up,scheduled,active" doc:"Derived in the store: not published, past the end, usage limit reached, before the start instant, or active"`
	DiscountType       string                  `json:"discount_type" enum:"percent,fixed_cart,fixed_product"`
	Amount             string                  `json:"amount"`
	Description        string                  `json:"description"`
	ExpiresAt          string                  `json:"expires_at,omitempty" doc:"Last active instant in store wall time. Write YYYY-MM-DDTHH:mm or a date (23:59:59), empty for no expiry. Reads include seconds. A missing local minute is refused, a repeated one uses the earlier instant. Overrides date_expires."`
	DateExpires        string                  `json:"date_expires,omitempty" doc:"YYYY-MM-DD in the store's time zone"`
	UsageCount         int                     `json:"usage_count"`
	UsageLimit         *int                    `json:"usage_limit" nullable:"true"`
	UsageLimitPerUser  *int                    `json:"usage_limit_per_user" nullable:"true"`
	IndividualUse      bool                    `json:"individual_use"`
	FreeShipping       bool                    `json:"free_shipping"`
	ExcludeSaleItems   bool                    `json:"exclude_sale_items"`
	MinimumAmount      string                  `json:"minimum_amount"`
	MaximumAmount      string                  `json:"maximum_amount"`
	ProductIDs         []int64                 `json:"product_ids"`
	ExcludedProductIDs []int64                 `json:"excluded_product_ids"`
	Combinations       *[]string               `json:"combinations,omitempty"`
	MarketIDs          []string                `json:"market_ids"`
	Rules              discounts.DiscountRules `json:"rules"`
	DateModified       string                  `json:"date_modified"`
}

// DiscountInput is a create or a partial update: omitted fields are left as they are.
type DiscountInput struct {
	Method             *string                  `json:"method,omitempty" enum:"code,automatic" doc:"Fixed at creation; defaults to code"`
	Title              *string                  `json:"title,omitempty" maxLength:"100" doc:"Required for automatic discounts"`
	Code               *string                  `json:"code,omitempty" minLength:"1" maxLength:"100" doc:"Code discounts only; an automatic discount's internal code is assigned"`
	Status             *string                  `json:"status,omitempty" enum:"publish,draft"`
	DiscountType       *string                  `json:"discount_type,omitempty" enum:"percent,fixed_cart,fixed_product"`
	Amount             *string                  `json:"amount,omitempty" pattern:"^\\d+(\\.\\d{1,4})?$"`
	Description        *string                  `json:"description,omitempty" maxLength:"1000"`
	ExpiresAt          *string                  `json:"expires_at,omitempty" pattern:"^(\\d{4}-\\d{2}-\\d{2}(T\\d{2}:\\d{2}(:\\d{2})?)?)?$" doc:"Last active instant in store wall time. Write YYYY-MM-DDTHH:mm or a date (23:59:59), empty for no expiry. Reads include seconds. A missing local minute is refused, a repeated one uses the earlier instant. Overrides date_expires."`
	DateExpires        *string                  `json:"date_expires,omitempty" pattern:"^(\\d{4}-\\d{2}-\\d{2})?$" doc:"Last active day in the store's time zone; empty removes the expiry"`
	UsageLimit         *int                     `json:"usage_limit,omitempty" minimum:"0" doc:"0 removes the limit"`
	UsageLimitPerUser  *int                     `json:"usage_limit_per_user,omitempty" minimum:"0" doc:"0 removes the limit"`
	IndividualUse      *bool                    `json:"individual_use,omitempty"`
	FreeShipping       *bool                    `json:"free_shipping,omitempty"`
	ExcludeSaleItems   *bool                    `json:"exclude_sale_items,omitempty"`
	MinimumAmount      *string                  `json:"minimum_amount,omitempty" pattern:"^(\\d+(\\.\\d{1,4})?)?$"`
	MaximumAmount      *string                  `json:"maximum_amount,omitempty" pattern:"^(\\d+(\\.\\d{1,4})?)?$"`
	ProductIDs         *[]int64                 `json:"product_ids,omitempty" maxItems:"200"`
	ExcludedProductIDs *[]int64                 `json:"excluded_product_ids,omitempty" maxItems:"200"`
	Combinations       *[]string                `json:"combinations,omitempty" maxItems:"3" uniqueItems:"true"`
	MarketIDs          *[]string                `json:"market_ids,omitempty" maxItems:"50" uniqueItems:"true" doc:"Eligible markets; empty means all; omission preserves the scope"`
	Rules              *discounts.DiscountRules `json:"rules,omitempty" doc:"Complete rule replacement; omit to preserve"`
}

func (in DiscountInput) input() discounts.DiscountInput {
	// EmailRestrictions stays nil: the stored list is neither sent nor changed.
	return discounts.DiscountInput{
		Method: in.Method, Title: in.Title, Code: in.Code, Status: in.Status, DiscountType: in.DiscountType, Amount: in.Amount,
		Description: in.Description, DateExpires: in.DateExpires, ExpiresAt: in.ExpiresAt, UsageLimit: in.UsageLimit, UsageLimitPerUser: in.UsageLimitPerUser,
		IndividualUse: in.IndividualUse, FreeShipping: in.FreeShipping, ExcludeSaleItems: in.ExcludeSaleItems,
		MinimumAmount: in.MinimumAmount, MaximumAmount: in.MaximumAmount, ProductIDs: in.ProductIDs, ExcludedProductIDs: in.ExcludedProductIDs,
		Combinations: in.Combinations, MarketIDs: in.MarketIDs, Rules: in.Rules,
	}
}

// discountDTO refuses a discount without a version (an older Bridge): a conditional writer must never
// be handed an unversioned read.
func discountDTO(d discounts.Discount, e error) (Discount, error) {
	if e == nil {
		d, e = discounts.Versioned(d)
	}
	if e != nil {
		return Discount{}, mapError(e)
	}
	return Discount{
		ID: d.ID, Version: d.Version, Method: d.Method, Title: d.Title, Code: d.Code, Status: d.Status, State: d.State,
		DiscountType: d.DiscountType, Amount: d.Amount, Description: d.Description, DateExpires: d.DateExpires, ExpiresAt: d.ExpiresAt,
		UsageCount: d.UsageCount, UsageLimit: d.UsageLimit, UsageLimitPerUser: d.UsageLimitPerUser,
		IndividualUse: d.IndividualUse, FreeShipping: d.FreeShipping, ExcludeSaleItems: d.ExcludeSaleItems,
		MinimumAmount: d.MinimumAmount, MaximumAmount: d.MaximumAmount, ProductIDs: d.ProductIDs, ExcludedProductIDs: d.ExcludedProductIDs,
		Combinations: d.Combinations, MarketIDs: d.MarketIDs, Rules: d.Rules, DateModified: d.DateModified,
	}, nil
}

type discountPath struct {
	ID int64 `path:"discount_id" minimum:"1"`
}
type discountsInput struct {
	Page    int    `query:"page" minimum:"1" maximum:"100000" default:"1"`
	PerPage int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
	Q       string `query:"q" maxLength:"200"`
	State   string `query:"state" enum:"active,scheduled,expired,draft" doc:"Only discounts in this state; expired covers used-up ones. Omit for all."`
}
type discountsOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[Discount]]
}
type discountOutput struct {
	Body platformhttp.Envelope[Discount]
}
type createDiscountInput struct {
	Body struct {
		Discount       DiscountInput `json:"discount"`
		IdempotencyKey string        `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$" doc:"Chosen by the caller; repeating it returns the original discount"`
	}
}
type updateDiscountInput struct {
	ID   int64 `path:"discount_id" minimum:"1"`
	Body struct {
		Discount        DiscountInput `json:"discount"`
		ExpectedVersion string        `json:"expected_version" minLength:"1" maxLength:"64"`
	}
}
type endDiscountInput struct {
	ID   int64 `path:"discount_id" minimum:"1"`
	Body struct {
		ExpectedVersion string `json:"expected_version" minLength:"1" maxLength:"64"`
	}
}
type deleteDiscountInput struct {
	ID              int64  `path:"discount_id" minimum:"1"`
	ExpectedVersion string `query:"expected_version" required:"true" minLength:"1" maxLength:"64"`
}

func (h *Handler) registerDiscounts(api huma.API) {
	nativeroutes.RegisterNativeRules(api, h.discounts, h.operation)
	huma.Register(api, h.operation("integrationOrderDiscountAllocations", "GET", "/orders/{order_id}/discount-allocations", "orders.read", "Page through all rule-by-line allocations"), h.orderAllocations)
	huma.Register(api, h.operation("integrationListDiscounts", "GET", "/discounts", "discounts.read", "List code and automatic discounts with their versions"), h.listDiscounts)
	huma.Register(api, h.operation("integrationGetDiscount", "GET", "/discounts/{discount_id}", "discounts.read", "Read a discount with its version"), h.getDiscount)
	op := h.operation("integrationCreateDiscount", "POST", "/discounts", "discounts.write", "Create a discount with a native idempotency key; retry with the same key")
	op.DefaultStatus = 201
	huma.Register(api, op, h.createDiscount)
	huma.Register(api, h.operation("integrationUpdateDiscount", "PATCH", "/discounts/{discount_id}", "discounts.write", "Update a discount only at the expected version"), h.updateDiscount)
	huma.Register(api, h.operation("integrationEndDiscount", "POST", "/discounts/{discount_id}/end", "discounts.write", "Stop a discount for new carts and checkouts, keeping its history"), h.endDiscount)
	op = h.operation("integrationDeleteDiscount", "DELETE", "/discounts/{discount_id}", "discounts.write", "Delete a never-used discount at the expected version")
	op.DefaultStatus = 204
	huma.Register(api, op, h.deleteDiscount)
}

func (h *Handler) listDiscounts(ctx context.Context, in *discountsInput) (*discountsOutput, error) {
	rows, res, e := h.discounts.List(ctx, admission(ctx).StoreID, discounts.ListQuery{Search: in.Q, State: in.State, Page: in.Page, PerPage: in.PerPage})
	if e != nil {
		return nil, mapError(e)
	}
	out := make([]Discount, 0, len(rows))
	for _, row := range rows {
		d, e := discountDTO(row, nil)
		if e != nil {
			return nil, e
		}
		out = append(out, d)
	}
	return &discountsOutput{Body: platformhttp.List(out, wooerr.PageInfo(in.Page, res))}, nil
}

func (h *Handler) getDiscount(ctx context.Context, in *discountPath) (*discountOutput, error) {
	return discountResult(h.discounts.Get(ctx, admission(ctx).StoreID, in.ID))
}

func (h *Handler) createDiscount(ctx context.Context, in *createDiscountInput) (*discountOutput, error) {
	d := in.Body.Discount
	if d.Method != nil && *d.Method == "automatic" && d.Code != nil {
		return nil, platformhttp.NewHumaError(422, "automatic_code_assigned", "an automatic discount's internal code is assigned; do not send code",
			platformhttp.ErrorDetail{Field: "body.discount.code", Message: "not accepted for automatic discounts"})
	}
	return discountResult(h.discounts.CreateOnce(ctx, actor(ctx), in.Body.IdempotencyKey, d.input()))
}

func (h *Handler) updateDiscount(ctx context.Context, in *updateDiscountInput) (*discountOutput, error) {
	return discountResult(h.discounts.UpdateAt(ctx, actor(ctx), in.ID, in.Body.ExpectedVersion, in.Body.Discount.input()))
}

func (h *Handler) endDiscount(ctx context.Context, in *endDiscountInput) (*discountOutput, error) {
	return discountResult(h.discounts.End(ctx, actor(ctx), in.ID, in.Body.ExpectedVersion))
}

func (h *Handler) deleteDiscount(ctx context.Context, in *deleteDiscountInput) (*struct{}, error) {
	return nil, mapError(h.discounts.DeleteAt(ctx, actor(ctx), in.ID, in.ExpectedVersion))
}

func discountResult(d discounts.Discount, e error) (*discountOutput, error) {
	out, e := discountDTO(d, e)
	if e != nil {
		return nil, e
	}
	return &discountOutput{Body: platformhttp.Data(out)}, nil
}

type orderAllocationPage struct {
	ID        int64 `path:"order_id" minimum:"1"`
	AfterRule int64 `query:"after_rule_id" minimum:"0"`
	AfterLine int64 `query:"after_line_id" minimum:"0"`
	Limit     int32 `query:"limit" minimum:"1" maximum:"100" default:"50"`
}
type orderAllocationOutput struct {
	Body platformhttp.Envelope[[]pricing.OrderDiscountAllocation]
}

func (h *Handler) orderAllocations(ctx context.Context, in *orderAllocationPage) (*orderAllocationOutput, error) {
	if h.orders == nil {
		return nil, platformhttp.NewHumaError(503, "orders_unavailable", "orders are unavailable")
	}
	rows, err := h.orders.AllocationPage(ctx, in.ID, in.AfterRule, in.AfterLine, in.Limit)
	if err != nil {
		return nil, mapError(err)
	}
	return &orderAllocationOutput{Body: platformhttp.Data(rows)}, nil
}
