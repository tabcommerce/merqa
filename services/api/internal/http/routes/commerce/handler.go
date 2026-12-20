package commerce

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	module "tabcommerce.io/api/internal/modules/commerce"
	"tabcommerce.io/api/internal/modules/content"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ service *module.Service }

func NewHandler(s *module.Service) *Handler { return &Handler{service: s} }

type output struct {
	Body platformhttp.Envelope[CommerceSnapshot]
}

func result(v module.Snapshot, err error) (*output, error) {
	if err != nil {
		return nil, wooerr.Map(err)
	}
	out := CommerceSnapshot{Group: v.Group, Version: v.Version, Fields: []CommerceField{}}
	for _, f := range v.Fields {
		choices := []CommerceChoice{}
		for _, c := range f.Choices {
			choices = append(choices, CommerceChoice(c))
		}
		out.Fields = append(out.Fields, CommerceField{ID: f.ID, Label: f.Label, Help: f.Help, Type: f.Type, Value: f.Value, DefaultValue: f.DefaultValue, PublicationState: f.PublicationState, PreviewURL: f.PreviewURL, Readonly: f.Readonly, Choices: choices})
	}
	return &output{Body: platformhttp.Data(out)}, nil
}

type policyOutput struct {
	Body platformhttp.Envelope[content.ContentEntry]
}

func (h *Handler) Register(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "savePolicy", Method: http.MethodPut, Path: "/api/v1/commerce/policies/{policy}", Tags: []string{"commerce"}, Summary: "Save a written policy and assign its page atomically", MaxBodyBytes: 2 * 1024 * 1024, Errors: []int{401, 403, 404, 409, 422}}, func(ctx context.Context, in *struct {
		Policy string `path:"policy" enum:"returns,privacy,terms,shipping,contact,legal,cancellation"`
		Body   module.PolicyMutation
	}) (*policyOutput, error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		page, err := h.service.SavePolicy(ctx, actor, in.Policy, in.Body)
		if err != nil {
			return nil, wooerr.Map(err)
		}
		return &policyOutput{Body: platformhttp.Data(page)}, nil
	})

	huma.Register(api, huma.Operation{OperationID: "getCommerceSettings", Method: "GET", Path: "/api/v1/commerce/{group}", Tags: []string{"commerce"}}, func(ctx context.Context, in *struct {
		Group string `path:"group" enum:"general,checkout,taxes,inventory,privacy,policies,payments,storefront,brand"`
	}) (*output, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		v, err := h.service.Get(ctx, store, in.Group)
		if _, ok := identity.Support(ctx); ok && in.Group == "payments" {
			fields := []module.Field{}
			for _, field := range v.Fields {
				switch field.ID {
				case "bacs.enabled", "cod.enabled", "cheque.enabled":
					field.Readonly = true
					fields = append(fields, field)
				}
			}
			v.Fields = fields
		}
		return result(v, err)
	})
	huma.Register(api, huma.Operation{OperationID: "saveCommerceSettings", Method: "PUT", Path: "/api/v1/commerce/{group}", Tags: []string{"commerce"}, MaxBodyBytes: 2 * 1024 * 1024, Errors: []int{401, 403, 409, 422, 503}}, func(ctx context.Context, in *struct {
		Group string `path:"group" enum:"general,checkout,taxes,inventory,privacy,policies,payments,storefront,brand"`
		Body  CommerceMutation
	}) (*output, error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		return result(h.service.Save(ctx, actor, in.Group, module.Mutation{ConfirmCurrencyChange: in.Body.ConfirmCurrencyChange, Version: in.Body.Version, Key: in.Body.Key, Values: in.Body.Values}))
	})

	// The store's arrangement of WooCommerce's additional checkout fields (checkout-layout.md
	// "Field editor and visibility"). Definitions only: never shopper values.
	huma.Register(api, huma.Operation{OperationID: "getCheckoutFieldSettings", Method: http.MethodGet, Path: "/api/v1/checkout-fields", Tags: []string{"commerce"},
		Summary: "List the store's additional checkout fields and their order and visibility", Errors: []int{401, 403, 503}}, func(ctx context.Context, _ *struct{}) (*fieldsOutput, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		return fieldsResult(h.service.CheckoutFields(ctx, store))
	})
	huma.Register(api, huma.Operation{OperationID: "saveCheckoutFieldSettings", Method: http.MethodPut, Path: "/api/v1/checkout-fields", Tags: []string{"commerce"}, MaxBodyBytes: 64 * 1024,
		Summary: "Save the order and visibility of the store's additional checkout fields", Errors: []int{401, 403, 422, 503}}, func(ctx context.Context, in *struct {
		Body CheckoutFieldLayout
	}) (*fieldsOutput, error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		return fieldsResult(h.service.SaveCheckoutFields(ctx, actor, module.CheckoutFieldLayout{Order: in.Body.Order, Hidden: in.Body.Hidden}))
	})
}

type fieldsOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[module.CheckoutFields]
}

func fieldsResult(v module.CheckoutFields, err error) (*fieldsOutput, error) {
	if errors.Is(err, module.ErrInvalidLayout) {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &fieldsOutput{CacheControl: "private, no-store", Body: platformhttp.Data(v)}, nil
}
