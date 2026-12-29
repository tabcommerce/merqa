package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"tabcommerce.io/domain/storefront/data"
	platformhttp "tabcommerce.io/platform/http"
	cartroutes "tabcommerce.io/storefront/internal/http/routes/cart"
	"tabcommerce.io/storefront/internal/modules/catalog"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
)

type hostKey struct{}
type buyerKey struct{}
type buyerCookies struct{ token, session string }
type input struct {
	Market  string `query:"market" pattern:"^[a-z][a-z0-9-]{0,31}$" doc:"Market id; absent means the primary market"`
	Locale  string `query:"locale" pattern:"^[A-Za-z_]{2,20}$" doc:"One of the market's languages; absent means its default"`
	Body    data.ProductQuery
	RawBody []byte
}
type output struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[data.ProductQueryResult]
}

func Register(r chi.Router, svc *catalog.Service, logger *slog.Logger, secure bool) {
	platformhttp.InstallHumaErrorEnvelopeWithLogger(logger)
	config := huma.DefaultConfig("Project W Storefront API", "1.0.0")
	config.CreateHooks = nil
	config.OpenAPIPath = ""
	config.DocsPath = ""
	config.SchemasPath = ""
	api := humachi.New(r, config)
	cookies := cartroutes.Cookies{Secure: secure}
	scheme := "http://"
	if secure {
		scheme = "https://"
	}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		ctx.SetHeader("Cache-Control", "no-store")
		if origin := ctx.Header("Origin"); (origin == "" || origin == scheme+ctx.Host()) && ctx.Header("Sec-Fetch-Site") != "cross-site" {
			req, _ := humachi.Unwrap(ctx)
			buyer := buyerCookies{cookies.Token(req), cookies.AccountSession(req)}
			if buyer.token != "" && buyer.session != "" {
				ctx = huma.WithValue(ctx, buyerKey{}, buyer)
			}
		}
		next(huma.WithValue(ctx, hostKey{}, ctx.Host()))
	})
	registerDiscovery(api, svc, secure)
	huma.Register(api, huma.Operation{OperationID: "queryProducts", Method: http.MethodPost, Path: "/api/storefront/v1/products/query", MaxBodyBytes: 128 * 1024}, func(ctx context.Context, in *input) (*output, error) {
		if err := rejectNullQueryFields(in.RawBody); err != nil {
			return nil, err
		}
		host := ctx.Value(hostKey{}).(string)
		buyer, personal := ctx.Value(buyerKey{}).(buyerCookies)
		out, err := svc.QueryForBuyer(ctx, host, in.Market, in.Locale, in.Body, buyer.token, buyer.session)
		if errors.Is(err, sites.ErrUnknownHost) || errors.Is(err, sites.ErrPreviewExpired) {
			return nil, huma.Error404NotFound("Store not found")
		}
		if errors.Is(err, catalog.ErrUnknownMarket) {
			return nil, huma.Error400BadRequest("This store has no such market or language")
		}
		if err != nil {
			var upstream *storeapi.Error
			if errors.As(err, &upstream) {
				status := 0
				switch upstream.Code {
				case "merqa_bad_filter", "merqa_bad_cursor", "merqa_filters_unavailable", "merqa_pagination_limit":
					status = http.StatusBadRequest
				case "merqa_collection_not_found":
					status = http.StatusNotFound
				case "merqa_cursor_expired", "merqa_stale_cursor":
					status = http.StatusConflict
				case "merqa_index_not_ready", "merqa_query_budget_exceeded", "merqa_query_failed", "merqa_cursor_unavailable":
					status = http.StatusServiceUnavailable
				}
				if status != 0 && status == upstream.Status {
					return nil, platformhttp.NewHumaError(status, upstream.Code, upstream.Message)
				}
				if upstream.Status == http.StatusBadRequest {
					return nil, huma.Error400BadRequest(upstream.Message)
				}
			}
			logger.WarnContext(ctx, "catalog query unavailable", "error", err)
			return nil, huma.Error503ServiceUnavailable("Product search is temporarily unavailable")
		}
		policy := "no-store"
		if personal {
			policy = "private, no-store"
		}
		return &output{CacheControl: policy, Body: platformhttp.Data(*out)}, nil
	})
}

// Huma treats optional null properties as omitted. Keep that distinction at
// this boundary so null cannot silently remove a filter or pagination mode.
func rejectNullQueryFields(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return huma.Error422UnprocessableEntity("Expected a catalog query object")
	}
	reject := func(object map[string]json.RawMessage) error {
		for _, value := range object {
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return huma.Error422UnprocessableEntity("Catalog query fields cannot be null")
			}
		}
		return nil
	}
	if err := reject(fields); err != nil {
		return err
	}
	if filters, ok := fields["filters"]; ok {
		var conditions []map[string]json.RawMessage
		if err := json.Unmarshal(filters, &conditions); err != nil {
			return huma.Error422UnprocessableEntity("Expected filter objects")
		}
		for _, condition := range conditions {
			if condition == nil {
				return huma.Error422UnprocessableEntity("Expected a filter object")
			}
			if err := reject(condition); err != nil {
				return err
			}
		}
	}
	return nil
}
