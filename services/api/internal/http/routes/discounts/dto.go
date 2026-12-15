package discounts

import (
	"tabcommerce.io/api/internal/modules/discounts"
	platformhttp "tabcommerce.io/platform/http"
)

type listInput struct {
	Page    int    `query:"page" minimum:"1" default:"1"`
	PerPage int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
	Q       string `query:"q" maxLength:"200"`
	State   string `query:"state" enum:"active,scheduled,expired,draft" doc:"Only discounts in this state; expired covers used-up ones. Omit for all."`
}

type listOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[discounts.Discount]]
}

type idPath struct {
	ID int64 `path:"discount_id" minimum:"1"`
}

type couponOutput struct {
	Body platformhttp.Envelope[discounts.Discount]
}

type createdOutput struct {
	Status int
	Body   platformhttp.Envelope[discounts.Discount]
}

type createInput struct {
	Body DiscountCreateBody
}

type DiscountCreateBody struct {
	discounts.DiscountInput
	// IdempotencyKey: one per create attempt. A repeat with the same key returns the first discount.
	IdempotencyKey string `json:"idempotency_key,omitempty" pattern:"^[A-Za-z0-9_-]{16,100}$"`
}

type updateInput struct {
	ID   int64 `path:"discount_id" minimum:"1"`
	Body struct {
		Discount discounts.DiscountInput `json:"discount"`
	}
}

type impactInput struct {
	Body struct {
		DiscountID int64                   `json:"discount_id,omitempty" minimum:"0" doc:"The saved discount the draft edits; omit for a new discount"`
		Discount   discounts.DiscountInput `json:"discount" doc:"The fields a save would send: for a saved discount only the changed ones"`
	}
}

type impactOutput struct {
	Body platformhttp.Envelope[discounts.PriorPriceImpact]
}

type deleteInput struct {
	ID int64 `path:"discount_id" minimum:"1"`
}
