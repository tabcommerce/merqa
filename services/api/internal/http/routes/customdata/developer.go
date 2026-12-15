package customdata

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/api/internal/modules/developer"
	platformhttp "tabcommerce.io/platform/http"
)

// The local theme editor connects settings to Custom Data like the Admin
// editor: these mirror the five reads its source picker makes (definitions,
// one definition, field definitions, entries, one entry), for a developer
// device grant with theme.read, on the grant's store only. Nothing changes.

type DeveloperAuth struct {
	Authorization string `header:"Authorization" maxLength:"128"`
}

type devDefinitionsList struct {
	DeveloperAuth
	DefinitionsListInput
}
type devDefinitionsGet struct {
	DeveloperAuth
	DefinitionsGetInput
}
type devFieldsList struct {
	DeveloperAuth
	FieldsListInput
}
type devEntriesList struct {
	DeveloperAuth
	EntriesListInput
}
type devEntriesGet struct {
	DeveloperAuth
	EntriesGetInput
}

// WithDeveloper also serves the read-only developer Custom Data operations.
func (h *Handler) WithDeveloper(auth *developer.Service) *Handler {
	h.developer = auth
	h.developerRoutes = true
	return h
}

func (h *Handler) registerDeveloper(api huma.API) {
	op := func(id, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: http.MethodGet, Path: "/api/v1/developer/custom-data" + path, Summary: summary, Tags: []string{"developer"},
			Errors: []int{401, 404, 409, 422, 503, 504}, Middlewares: huma.Middlewares{func(c huma.Context, next func(huma.Context)) {
				c.SetHeader("Referrer-Policy", "no-referrer")
				next(c)
			}}}
	}
	huma.Register(api, op("listDeveloperCustomDataDefinitions", "/definitions", "List metaobject definitions for the local theme editor"), func(ctx context.Context, in *devDefinitionsList) (*output[customdata.CDDefinitionsListResult], error) {
		var result customdata.CDDefinitionsListResult
		return devRead(ctx, h, in.Authorization, "definitions/list", &in.DefinitionsListInput, &result)
	})
	huma.Register(api, op("getDeveloperCustomDataDefinition", "/definitions/{id}", "Read a metaobject definition for the local theme editor"), func(ctx context.Context, in *devDefinitionsGet) (*output[customdata.CDDefinitionsGetResult], error) {
		var result customdata.CDDefinitionsGetResult
		return devRead(ctx, h, in.Authorization, "definitions/get", map[string]string{"id": in.ID}, &result)
	})
	huma.Register(api, op("listDeveloperCustomDataFields", "/fields", "List field definitions for the local theme editor"), func(ctx context.Context, in *devFieldsList) (*output[customdata.CDFieldsListResult], error) {
		var result customdata.CDFieldsListResult
		return devRead(ctx, h, in.Authorization, "fields/list", &in.FieldsListInput, &result)
	})
	huma.Register(api, op("listDeveloperCustomDataEntries", "/entries", "List metaobject entries for the local theme editor"), func(ctx context.Context, in *devEntriesList) (*output[customdata.CDEntriesListResult], error) {
		var result customdata.CDEntriesListResult
		return devRead(ctx, h, in.Authorization, "entries/list", &in.EntriesListInput, &result)
	})
	huma.Register(api, op("getDeveloperCustomDataEntry", "/entries/{id}", "Read a metaobject entry for the local theme editor"), func(ctx context.Context, in *devEntriesGet) (*output[customdata.CDEntriesGetResult], error) {
		var result customdata.CDEntriesGetResult
		return devRead(ctx, h, in.Authorization, "entries/get", map[string]string{"id": in.ID}, &result)
	})
}

func devRead[T any](ctx context.Context, h *Handler, header, operation string, input any, result *T) (*output[T], error) {
	store, err := h.developerStore(ctx, header)
	if err != nil {
		return nil, err
	}
	return reply(*result, h.service.Read(ctx, store, operation, input, result))
}

func (h *Handler) developerStore(ctx context.Context, header string) (uuid.UUID, error) {
	parts := strings.Fields(header)
	if len(parts) != 2 || parts[0] != "Bearer" {
		return uuid.Nil, platformhttp.NewHumaError(http.StatusUnauthorized, "device_unauthorized", "Developer authorization required")
	}
	id, err := h.developer.Authorize(ctx, parts[1], "theme.read")
	if err != nil {
		return uuid.Nil, platformhttp.NewHumaError(http.StatusUnauthorized, "device_unauthorized", "Developer authorization ended")
	}
	return id.StoreID, nil
}
