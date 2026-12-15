package customdata

import (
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
	"tabcommerce.io/storefront/internal/modules/customdata"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
	themerefs "tabcommerce.io/themeproto/refs"
)

type hostKey struct{}
type queryInput struct {
	Market string `query:"market" pattern:"^[a-z][a-z0-9-]{0,31}$"`
	Locale string `query:"locale" pattern:"^[A-Za-z_]{2,20}$"`
	Body   struct {
		Type         string                 `json:"type" pattern:"^[a-z][a-z0-9_]{0,63}$"`
		First        int                    `json:"first,omitempty" minimum:"1" maximum:"50" default:"24"`
		After        string                 `json:"after,omitempty" minLength:"1" maxLength:"4096"`
		Query        string                 `json:"query,omitempty" maxLength:"100"`
		Sort         string                 `json:"sort,omitempty" enum:"id,handle,name"`
		Reverse      bool                   `json:"reverse,omitempty"`
		IncludeTotal bool                   `json:"include_total,omitempty"`
		Select       [][]themerefs.DataStep `json:"select" maxItems:"20" nullable:"false"`
	}
	RawBody []byte
}
type queryOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[data.MetaobjectQueryResult]
}

func Register(r chi.Router, svc *customdata.Service, logger *slog.Logger) {
	platformhttp.InstallHumaErrorEnvelopeWithLogger(logger)
	config := huma.DefaultConfig("Project W Storefront API", "1.0.0")
	config.CreateHooks = nil
	config.OpenAPIPath = ""
	config.DocsPath = ""
	config.SchemasPath = ""
	api := humachi.New(r, config)
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		ctx.SetHeader("Cache-Control", "no-store")
		next(huma.WithValue(ctx, hostKey{}, ctx.Host()))
	})
	huma.Register(api, huma.Operation{OperationID: "queryPublicMetaobjects", Method: http.MethodPost, Path: "/api/storefront/v1/metaobjects/query", MaxBodyBytes: 128 * 1024}, func(ctx context.Context, in *queryInput) (*queryOutput, error) {
		var raw any
		if json.Unmarshal(in.RawBody, &raw) != nil || containsNull(raw) {
			return nil, huma.Error422UnprocessableEntity("Query properties cannot be null")
		}
		b := in.Body
		if len(b.Select)*b.First > 200 {
			return nil, huma.Error422UnprocessableEntity("Selection budget exceeded")
		}
		for _, path := range b.Select {
			if err := themerefs.ValidateDataSelection(themerefs.DataSelection{Root: themerefs.Ref{Kind: "metaobject", ID: "1"}, Path: path}); err != nil {
				return nil, huma.Error422UnprocessableEntity("Invalid field selection")
			}
		}
		out, err := svc.Query(ctx, ctx.Value(hostKey{}).(string), in.Market, in.Locale, data.MetaobjectQuery{Type: b.Type, First: b.First, After: b.After, Query: b.Query, Sort: b.Sort, Reverse: b.Reverse, IncludeTotal: b.IncludeTotal, Select: b.Select})
		if errors.Is(err, sites.ErrUnknownHost) || errors.Is(err, sites.ErrPreviewExpired) {
			return nil, huma.Error404NotFound("Store not found")
		}
		if errors.Is(err, customdata.ErrUnknownMarket) {
			return nil, huma.Error400BadRequest("Unknown market or language")
		}
		switch {
		case errors.Is(err, customdata.ErrTypeNotFound):
			return nil, platformhttp.NewHumaError(404, "merqa_custom_data_not_found", "Custom Data type not found")
		case errors.Is(err, customdata.ErrInvalidQuery):
			return nil, platformhttp.NewHumaError(422, "merqa_custom_data_invalid_query", "Unsupported Custom Data query")
		case errors.Is(err, customdata.ErrCursor):
			return nil, platformhttp.NewHumaError(409, "merqa_custom_data_cursor_invalid", "Restart this query from the first page")
		case errors.Is(err, customdata.ErrQueryBudget):
			return nil, platformhttp.NewHumaError(422, "merqa_custom_data_query_budget_exceeded", "Custom Data query exceeds its budget")
		}
		if err != nil {
			var upstream *storeapi.Error
			if errors.As(err, &upstream) {
				statuses := map[string]int{"merqa_custom_data_not_found": 404, "merqa_custom_data_cursor_invalid": 409, "merqa_custom_data_invalid": 422, "merqa_custom_data_invalid_query": 422, "merqa_custom_data_query_budget_exceeded": 422}
				if status := statuses[upstream.Code]; status != 0 && status == upstream.Status {
					return nil, platformhttp.NewHumaError(status, upstream.Code, "Custom Data query rejected")
				}
			}
			logger.WarnContext(ctx, "custom data query unavailable")
			return nil, huma.Error503ServiceUnavailable("Custom Data query is temporarily unavailable")
		}
		return &queryOutput{CacheControl: "no-store", Body: platformhttp.Data(*out)}, nil
	})
}
func containsNull(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case map[string]any:
		for _, item := range x {
			if containsNull(item) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if containsNull(item) {
				return true
			}
		}
	}
	return false
}
