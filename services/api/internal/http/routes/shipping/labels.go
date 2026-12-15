package shipping

import (
	"context"
	"errors"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/shipping"
	platformhttp "tabcommerce.io/platform/http"
	labels "tabcommerce.io/platform/shippinglabels"
)

type labelOutput[T any] struct{ Body platformhttp.Envelope[T] }

type OrderLabelsPath struct {
	OrderID int64 `path:"order_id" minimum:"1"`
}

type labelPath struct {
	LabelID string `path:"label_id" pattern:"^[1-9][0-9]{0,18}$"`
}

func (p labelPath) id() (int64, error) {
	id, err := strconv.ParseInt(p.LabelID, 10, 64)
	if err != nil {
		return 0, huma.Error422UnprocessableEntity("Invalid shipping label ID")
	}
	return id, nil
}

type ProviderPath struct {
	Provider string `path:"provider" enum:"shippo,sendcloud"`
}

type providersResult struct {
	Providers []module.ProviderConnection `json:"providers"`
}

type labelsResult struct {
	Labels []module.Label `json:"labels"`
}

type ratesResult struct {
	Rates []module.LabelRate `json:"rates"`
}

func labelError(err error) error {
	var problem *labels.Problem
	switch {
	case errors.As(err, &problem):
		switch problem.Code {
		case "label_document_expired":
			return platformhttp.NewHumaError(410, "label_document_expired", problem.Message)
		case "connection_in_use":
			return platformhttp.NewHumaError(409, "connection_in_use", problem.Message)
		case "credential_rejected":
			return platformhttp.NewHumaError(409, "not_configured", problem.Message)
		case "label_conflict":
			return platformhttp.NewHumaError(409, "label_conflict", problem.Message)
		case "label_unavailable":
			return platformhttp.NewHumaError(409, "label_unavailable", problem.Message)
		case "not_configured":
			return platformhttp.NewHumaError(409, "not_configured", problem.Message)
		case "pickup_point_unavailable":
			return platformhttp.NewHumaError(409, "pickup_point_unavailable", problem.Message)
		case "rate_expired":
			return platformhttp.NewHumaError(409, "rate_expired", problem.Message)
		case "rate_mismatch":
			return platformhttp.NewHumaError(409, "rate_mismatch", problem.Message)
		case "customs_rejected":
			return platformhttp.NewHumaError(422, "invalid_customs", problem.Message)
		case "invalid_address":
			return platformhttp.NewHumaError(422, "invalid_address", problem.Message)
		case "invalid_api_key":
			return platformhttp.NewHumaError(422, "invalid_api_key", problem.Message)
		case "invalid_provider":
			return platformhttp.NewHumaError(422, "invalid_provider", problem.Message)
		case "invalid_rate":
			return platformhttp.NewHumaError(422, "invalid_rate", problem.Message)
		case "invalid_transaction":
			return platformhttp.NewHumaError(422, "invalid_transaction", problem.Message)
		case "no_rates":
			return platformhttp.NewHumaError(422, "invalid_shipping_rate", problem.Message)
		case "provider_without_points":
			return platformhttp.NewHumaError(422, "invalid_provider", problem.Message)
		case "shipment_rejected":
			return platformhttp.NewHumaError(422, "invalid_shipping", problem.Message)
		case "transaction_mismatch":
			return platformhttp.NewHumaError(422, "transaction_mismatch", problem.Message)
		case "carrier_unavailable":
			return platformhttp.NewHumaError(502, "carrier_unavailable", problem.Message)
		case "invalid_provider_response":
			return platformhttp.NewHumaError(502, "invalid_provider_response", problem.Message)
		}
		return huma.Error502BadGateway("Unexpected carrier response")
	case errors.Is(err, pgx.ErrNoRows):
		return platformhttp.NewHumaError(404, "not_found", "Shipping resource not found")
	default:
		return err
	}
}

func labelOp(method, path, id string) huma.Operation {
	return huma.Operation{Method: method, Path: path, OperationID: id, Tags: []string{"shipping"}, Errors: []int{401, 403, 404, 409, 422, 502, 503}}
}

func registerLabel[I, O any](api huma.API, h *Handler, op huma.Operation, permission string, fn func(context.Context, *I) (O, error)) {
	huma.Register(api, op, func(ctx context.Context, in *I) (*labelOutput[O], error) {
		if err := identity.Permit(ctx, permission); err != nil {
			return nil, err
		}
		if h.labels == nil {
			return nil, huma.Error503ServiceUnavailable("Shipping labels unavailable")
		}
		data, err := fn(ctx, in)
		if err != nil {
			return nil, labelError(err)
		}
		return &labelOutput[O]{Body: platformhttp.Data(data)}, nil
	})
}

func (h *Handler) registerLabels(api huma.API) {
	const providers = "/api/v1/shipping/providers"
	const list = "/api/v1/orders/{order_id}/shipping-labels"
	const label = "/api/v1/shipping-labels/{label_id}"
	registerLabel(api, h, labelOp("GET", providers, "listShippingProviders"), "orders.read", func(ctx context.Context, _ *struct{}) (providersResult, error) {
		rows, err := h.labels.Connections(ctx)
		return providersResult{rows}, err
	})
	registerLabel(api, h, labelOp("PUT", providers+"/{provider}", "connectShippingProvider"), "settings.manage", func(ctx context.Context, in *struct {
		Provider string `path:"provider" enum:"shippo"`
		Body     struct {
			Credentials module.ProviderCredentials `json:"credentials"`
		}
	}) (module.ProviderConnection, error) {
		return h.labels.Configure(ctx, in.Provider, &in.Body.Credentials)
	})
	registerLabel(api, h, labelOp("DELETE", providers+"/{provider}", "disconnectShippingProvider"), "settings.manage", func(ctx context.Context, in *ProviderPath) (module.ProviderConnection, error) {
		return h.labels.Configure(ctx, in.Provider, nil)
	})
	registerLabel(api, h, labelOp("GET", list, "listOrderShippingLabels"), "orders.read", func(ctx context.Context, in *OrderLabelsPath) (labelsResult, error) {
		rows, err := h.labels.ListLabels(ctx, in.OrderID)
		return labelsResult{rows}, err
	})
	registerLabel(api, h, labelOp("POST", list+"/rates", "quoteOrderShippingLabel"), "orders.read", func(ctx context.Context, in *struct {
		OrderLabelsPath
		Body module.RatesInput
	}) (ratesResult, error) {
		rows, err := h.labels.Rates(ctx, in.OrderID, in.Body)
		return ratesResult{rows}, err
	})
	registerLabel(api, h, labelOp("POST", list, "buyOrderShippingLabel"), "orders.write", func(ctx context.Context, in *struct {
		OrderLabelsPath
		Body module.BuyInput
	}) (module.Label, error) {
		return h.labels.Purchase(ctx, in.OrderID, in.Body)
	})
	registerLabel(api, h, labelOp("POST", label+"/void", "voidOrderShippingLabel"), "orders.write", func(ctx context.Context, in *labelPath) (module.Label, error) {
		id, err := in.id()
		if err != nil {
			return module.Label{}, err
		}
		return h.labels.Void(ctx, id)
	})
	type document struct {
		ContentType  string `header:"Content-Type"`
		CacheControl string `header:"Cache-Control"`
		Body         []byte
	}
	op := labelOp("GET", label+"/document", "getShippingLabelDocument")
	op.Errors = append(op.Errors, 410)
	op.Responses = map[string]*huma.Response{"200": {Description: "Label PDF", Content: map[string]*huma.MediaType{"application/pdf": {Schema: &huma.Schema{Type: "string", Format: "binary"}}}}}
	huma.Register(api, op, func(ctx context.Context, in *labelPath) (*document, error) {
		if err := identity.Permit(ctx, "orders.read"); err != nil {
			return nil, err
		}
		if h.labels == nil {
			return nil, huma.Error503ServiceUnavailable("Shipping labels unavailable")
		}
		id, err := in.id()
		if err != nil {
			return nil, err
		}
		raw, err := h.labels.Document(ctx, id)
		if err != nil {
			return nil, labelError(err)
		}
		return &document{"application/pdf", "private, no-store", raw}, nil
	})
}
