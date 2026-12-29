// Package customdata exposes the merchant custom-data API. Business validation stays in the module.
package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"net/http"
	"strings"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/api/internal/modules/developer"
	"tabcommerce.io/api/internal/modules/editor"
	"tabcommerce.io/api/internal/modules/themes"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct {
	service         *customdata.Service
	developer       *developer.Service
	developerRoutes bool
}

func NewHandler(service *customdata.Service) *Handler { return &Handler{service: service} }

type output[T any] struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[T]
}

func reply[T any](data T, err error) (*output[T], error) {
	if err != nil {
		return nil, mapError(err)
	}
	return &output[T]{CacheControl: "no-store", Body: platformhttp.Data(data)}, nil
}
func mapError(err error) error {
	var invalid *customdata.InvalidMetafield
	var conflict *customdata.CompanyIDConflict
	var address *customdata.InvalidCompanyAddress
	switch {
	case errors.As(err, &address):
		details := make([]platformhttp.ErrorDetail, 0, len(address.Fields))
		for _, issue := range address.Fields {
			details = append(details, platformhttp.ErrorDetail{Field: "body." + issue.Field, Message: issue.Message})
		}
		return platformhttp.NewHumaError(422, "merqa_custom_data_invalid", address.Error(), details...)
	case errors.As(err, &conflict):
		field := "body.external_id"
		if conflict.InitialLocation {
			field = "body.initial_location.external_id"
		}
		return platformhttp.NewHumaError(409, "company_external_id_in_use", conflict.Error(), platformhttp.ErrorDetail{Field: field, Message: conflict.Error()})
	case errors.Is(err, customdata.ErrCatalogPermission):
		return platformhttp.NewHumaError(http.StatusForbidden, "permission_required", "This role cannot change company catalog assignments.")
	case errors.Is(err, customdata.ErrEditConflict):
		return platformhttp.NewHumaError(409, "merqa_custom_data_revision_conflict", "The resource or command changed.")
	case errors.Is(err, customdata.ErrSchemaConflict):
		return platformhttp.NewHumaError(409, "merqa_custom_data_schema_conflict", "Reload the schema before saving.")
	case errors.Is(err, customdata.ErrQuota):
		return platformhttp.NewHumaError(409, "extension_quota", "The store's extension data allowance was exceeded.")
	case errors.As(err, &invalid):
		field := "body.operations"
		if invalid.Index >= 0 {
			field = fmt.Sprintf("body.operations[%d].value", invalid.Index)
		}
		return platformhttp.NewHumaError(422, "merqa_custom_data_invalid", invalid.Error(), platformhttp.ErrorDetail{Field: field, Message: invalid.Error(), Details: map[string]any{"path": invalid.Path}})
	case errors.Is(err, customdata.ErrInvalidEntry):
		return platformhttp.NewHumaError(422, "merqa_custom_data_invalid", "Invalid Custom Data input.")
	case errors.Is(err, customdata.ErrUnsupported):
		return platformhttp.NewHumaError(422, "merqa_custom_data_unsupported_operation", "This operation is not supported for this store.")
	case errors.Is(err, customdata.ErrCustomerAuthority):
		return platformhttp.NewHumaError(http.StatusServiceUnavailable, "customer_identity_unavailable", "Customer fields are not available on this installation.")
	case errors.Is(err, customdata.ErrReferenceInUse):
		return platformhttp.NewHumaError(409, "merqa_custom_data_reference_in_use", "This entry is referenced.")
	case errors.Is(err, pgx.ErrNoRows):
		return platformhttp.NewHumaError(404, "merqa_custom_data_not_found", "Custom Data resource not found.")
	case errors.Is(err, editor.ErrObjectNotPreviewable):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "object_not_previewable", "Turn on online store pages for this definition to preview it.")
	case errors.Is(err, editor.ErrPreviewQuota):
		return platformhttp.NewHumaError(http.StatusTooManyRequests, "preview_quota", "Too many previews are open. Try again in a few minutes.")
	case errors.Is(err, editor.ErrNotFound), errors.Is(err, themes.ErrNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "not_found", "Not found")
	case errors.Is(err, themes.ErrStoreExited):
		return platformhttp.NewHumaError(http.StatusConflict, "store_exited", "This store is disconnected.")
	}
	return err
}

// appendIdentity never round-trips arbitrary user JSON through floating-point values.
// Huma rejects identity properties in Body; the module additionally rejects duplicate keys.
func appendIdentity(raw []byte, identity map[string]string) json.RawMessage {
	body := strings.TrimSpace(string(raw))
	extra, _ := json.Marshal(identity)
	if len(identity) == 0 {
		return json.RawMessage(raw)
	}
	prefix := strings.TrimSpace(strings.TrimSuffix(body, "}"))
	separator := ","
	if prefix == "{" {
		separator = ""
	}
	return json.RawMessage(prefix + separator + string(extra[1:]))
}

type TypesInput struct {
}

func (h *Handler) Types(ctx context.Context, in *TypesInput) (*output[customdata.CDTypesResult], error) {
	var result customdata.CDTypesResult
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Read(ctx, store, "types", in, &result)
	return reply(result, err)
}

type DefinitionsCreateInput struct {
	Body    customdata.CDDefinitionsCreateRequest
	RawBody []byte
}

func (h *Handler) DefinitionsCreate(ctx context.Context, in *DefinitionsCreateInput) (*output[customdata.CDDefinitionsGetResult], error) {
	var result customdata.CDDefinitionsGetResult
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Write(ctx, actor, "definitions/create", appendIdentity(in.RawBody, nil), &result)
	return reply(result, err)
}

type DefinitionsUpdateInput struct {
	ID      string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Body    customdata.CDDefinitionsUpdateRequest
	RawBody []byte
}

func (h *Handler) DefinitionsUpdate(ctx context.Context, in *DefinitionsUpdateInput) (*output[customdata.CDDefinitionsGetResult], error) {
	var result customdata.CDDefinitionsGetResult
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Write(ctx, actor, "definitions/update", appendIdentity(in.RawBody, map[string]string{"id": in.ID}), &result)
	return reply(result, err)
}

type DefinitionsDeleteInput struct {
	ID      string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Body    customdata.CDDefinitionsDeleteRequest
	RawBody []byte
}

func (h *Handler) DefinitionsDelete(ctx context.Context, in *DefinitionsDeleteInput) (*output[customdata.CDDefinitionsDeleteResult], error) {
	var result customdata.CDDefinitionsDeleteResult
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Write(ctx, actor, "definitions/delete", appendIdentity(in.RawBody, map[string]string{"id": in.ID}), &result)
	return reply(result, err)
}

type DefinitionsGetInput struct {
	ID string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
}

func (h *Handler) DefinitionsGet(ctx context.Context, in *DefinitionsGetInput) (*output[customdata.CDDefinitionsGetResult], error) {
	var result customdata.CDDefinitionsGetResult
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Read(ctx, store, "definitions/get", map[string]string{"id": in.ID}, &result)
	return reply(result, err)
}

type DefinitionsListInput struct {
	First int    `query:"first" json:"first,omitempty" minimum:"1" maximum:"50" default:"25"`
	After string `query:"after" json:"after,omitempty"`
}

func (h *Handler) DefinitionsList(ctx context.Context, in *DefinitionsListInput) (*output[customdata.CDDefinitionsListResult], error) {
	var result customdata.CDDefinitionsListResult
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Read(ctx, store, "definitions/list", in, &result)
	return reply(result, err)
}

type FieldsCreateInput struct {
	Body    customdata.CDFieldsCreateRequest
	RawBody []byte
}

func (h *Handler) FieldsCreate(ctx context.Context, in *FieldsCreateInput) (*output[customdata.CDFieldsGetResult], error) {
	var result customdata.CDFieldsGetResult
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Write(ctx, actor, "fields/create", appendIdentity(in.RawBody, nil), &result)
	return reply(result, err)
}

type FieldsUpdateInput struct {
	ID      string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Body    customdata.CDFieldsUpdateRequest
	RawBody []byte
}

func (h *Handler) FieldsUpdate(ctx context.Context, in *FieldsUpdateInput) (*output[customdata.CDFieldsGetResult], error) {
	var result customdata.CDFieldsGetResult
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Write(ctx, actor, "fields/update", appendIdentity(in.RawBody, map[string]string{"id": in.ID}), &result)
	return reply(result, err)
}

type FieldsReindexInput struct {
	ID      string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Body    customdata.CDFieldsReindexRequest
	RawBody []byte
}

func (h *Handler) FieldsReindex(ctx context.Context, in *FieldsReindexInput) (*output[customdata.CDFieldsGetResult], error) {
	var result customdata.CDFieldsGetResult
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Write(ctx, actor, "fields/reindex", appendIdentity(in.RawBody, map[string]string{"id": in.ID}), &result)
	return reply(result, err)
}

type FieldsDeleteInput struct {
	ID      string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Body    customdata.CDFieldsDeleteRequest
	RawBody []byte
}

func (h *Handler) FieldsDelete(ctx context.Context, in *FieldsDeleteInput) (*output[customdata.CDFieldsDeleteResult], error) {
	var result customdata.CDFieldsDeleteResult
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Write(ctx, actor, "fields/delete", appendIdentity(in.RawBody, map[string]string{"id": in.ID}), &result)
	return reply(result, err)
}

type FieldsGetInput struct {
	ID string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
}

func (h *Handler) FieldsGet(ctx context.Context, in *FieldsGetInput) (*output[customdata.CDFieldsGetResult], error) {
	var result customdata.CDFieldsGetResult
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Read(ctx, store, "fields/get", map[string]string{"id": in.ID}, &result)
	return reply(result, err)
}

type FieldsListInput struct {
	First             int    `query:"first" json:"first,omitempty" minimum:"1" maximum:"50" default:"25"`
	After             string `query:"after" json:"after,omitempty"`
	OwnerType         string `query:"owner_type" json:"owner_type" required:"true" enum:"product,variant,collection,page,article,file,customer,order,shop,location,transfer,market,blog,company,company_location,draft_order,metaobject"`
	OwnerDefinitionID string `query:"owner_definition_id" json:"owner_definition_id,omitempty" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

func (h *Handler) FieldsList(ctx context.Context, in *FieldsListInput) (*output[customdata.CDFieldsListResult], error) {
	var result customdata.CDFieldsListResult
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Read(ctx, store, "fields/list", in, &result)
	return reply(result, err)
}

type EntriesCreateInput struct {
	Body    customdata.CDEntriesCreateRequest
	RawBody []byte
}

func (h *Handler) EntriesCreate(ctx context.Context, in *EntriesCreateInput) (*output[customdata.CDEntriesGetResult], error) {
	var result customdata.CDEntriesGetResult
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Write(ctx, actor, "entries/create", appendIdentity(in.RawBody, nil), &result)
	return reply(result, err)
}

type EntriesUpdateInput struct {
	ID      string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Body    customdata.CDEntriesUpdateRequest
	RawBody []byte
}

func (h *Handler) EntriesUpdate(ctx context.Context, in *EntriesUpdateInput) (*output[customdata.CDEntriesGetResult], error) {
	var result customdata.CDEntriesGetResult
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Write(ctx, actor, "entries/update", appendIdentity(in.RawBody, map[string]string{"id": in.ID}), &result)
	return reply(result, err)
}

type EntriesDeleteInput struct {
	ID      string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Body    customdata.CDEntriesDeleteRequest
	RawBody []byte
}

func (h *Handler) EntriesDelete(ctx context.Context, in *EntriesDeleteInput) (*output[customdata.CDEntriesDeleteResult], error) {
	var result customdata.CDEntriesDeleteResult
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Write(ctx, actor, "entries/delete", appendIdentity(in.RawBody, map[string]string{"id": in.ID}), &result)
	return reply(result, err)
}

type EntriesGetInput struct {
	ID string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
}

func (h *Handler) EntriesGet(ctx context.Context, in *EntriesGetInput) (*output[customdata.CDEntriesGetResult], error) {
	var result customdata.CDEntriesGetResult
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Read(ctx, store, "entries/get", map[string]string{"id": in.ID}, &result)
	return reply(result, err)
}

type EntriesListInput struct {
	First        int    `query:"first" json:"first,omitempty" minimum:"1" maximum:"50" default:"25"`
	After        string `query:"after" json:"after,omitempty"`
	DefinitionID string `query:"definition_id" json:"definition_id" required:"true" pattern:"^[1-9][0-9]{0,18}$"`
	Status       string `query:"status" json:"status,omitempty" enum:"draft,active"`
	Query        string `query:"query" json:"query,omitempty" maxLength:"100"`
}

func (h *Handler) EntriesList(ctx context.Context, in *EntriesListInput) (*output[customdata.CDEntriesListResult], error) {
	var result customdata.CDEntriesListResult
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Read(ctx, store, "entries/list", in, &result)
	return reply(result, err)
}

type MetafieldsGetInput struct {
	OwnerType string `path:"owner_type" enum:"product,variant,collection,page,article,file,customer,order,shop,location,transfer,market,blog,company,company_location,draft_order"`
	OwnerID   string `path:"owner_id" pattern:"^(0|[1-9][0-9]{0,18}|[a-z][a-z0-9-]{0,31})$"`
}

func (h *Handler) MetafieldsGet(ctx context.Context, in *MetafieldsGetInput) (*output[customdata.CDMetafieldsGetResult], error) {
	var result customdata.CDMetafieldsGetResult
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Read(ctx, store, "metafields/get", map[string]string{"owner_type": in.OwnerType, "owner_id": in.OwnerID}, &result)
	return reply(result, err)
}

type MetafieldsPatchInput struct {
	OwnerType string `path:"owner_type" enum:"product,variant,collection,page,article,file,customer,order,shop,location,transfer,market,blog,company,company_location,draft_order"`
	OwnerID   string `path:"owner_id" pattern:"^(0|[1-9][0-9]{0,18}|[a-z][a-z0-9-]{0,31})$"`
	Body      customdata.CDMetafieldsPatchRequest
	RawBody   []byte
}

func (h *Handler) MetafieldsPatch(ctx context.Context, in *MetafieldsPatchInput) (*output[customdata.CDMetafieldsGetResult], error) {
	var result customdata.CDMetafieldsGetResult
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Write(ctx, actor, "metafields/patch", appendIdentity(in.RawBody, map[string]string{"owner_type": in.OwnerType, "owner_id": in.OwnerID}), &result)
	return reply(result, err)
}

type ReferencesInput struct {
	First      int    `query:"first" json:"first,omitempty" minimum:"1" maximum:"50" default:"25"`
	After      string `query:"after" json:"after,omitempty"`
	TargetKind string `query:"target_kind" json:"target_kind" required:"true" enum:"product,variant,collection,page,article,file,customer,order,metaobject"`
	TargetID   string `query:"target_id" json:"target_id" required:"true" pattern:"^[1-9][0-9]{0,18}$"`
}

func (h *Handler) References(ctx context.Context, in *ReferencesInput) (*output[customdata.CDReferencesResult], error) {
	var result customdata.CDReferencesResult
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.Read(ctx, store, "references", in, &result)
	return reply(result, err)
}
func (h *Handler) Register(api huma.API) {
	if h.developerRoutes {
		h.registerDeveloper(api)
	}
	h.registerContexts(api)
	h.registerObjectPreview(api)
	huma.Register(api, huma.Operation{OperationID: "customDataTypes", Method: "GET", Path: "/api/v1/custom-data/types", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.Types)
	huma.Register(api, huma.Operation{OperationID: "listCompanyRecords", Method: "GET", Path: "/api/v1/custom-data/companies", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.CompanyList)
	huma.Register(api, huma.Operation{OperationID: "customDataDefinitionsCreate", Method: "POST", Path: "/api/v1/metaobject-definitions", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.DefinitionsCreate)
	huma.Register(api, huma.Operation{OperationID: "customDataDefinitionsUpdate", Method: "PATCH", Path: "/api/v1/metaobject-definitions/{id}", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.DefinitionsUpdate)
	huma.Register(api, huma.Operation{OperationID: "customDataDefinitionsDelete", Method: "DELETE", Path: "/api/v1/metaobject-definitions/{id}", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.DefinitionsDelete)
	huma.Register(api, huma.Operation{OperationID: "customDataDefinitionsGet", Method: "GET", Path: "/api/v1/metaobject-definitions/{id}", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.DefinitionsGet)
	huma.Register(api, huma.Operation{OperationID: "customDataDefinitionsList", Method: "GET", Path: "/api/v1/metaobject-definitions", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.DefinitionsList)
	huma.Register(api, huma.Operation{OperationID: "customDataFieldsCreate", Method: "POST", Path: "/api/v1/metafield-definitions", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.FieldsCreate)
	huma.Register(api, huma.Operation{OperationID: "saveCompanyRecord", Method: "POST", Path: "/api/v1/custom-data/companies", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.CompanySave)
	huma.Register(api, huma.Operation{OperationID: "validateCompanyVAT", Method: "POST", Path: "/api/v1/custom-data/companies/validate-vat", Tags: []string{"custom-data"}, MaxBodyBytes: 4096, Errors: []int{401, 403, 422}}, h.CompanyVAT)
	huma.Register(api, huma.Operation{OperationID: "customDataFieldsUpdate", Method: "PATCH", Path: "/api/v1/metafield-definitions/{id}", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.FieldsUpdate)
	huma.Register(api, huma.Operation{OperationID: "customDataFieldsReindex", Method: "POST", Path: "/api/v1/metafield-definitions/{id}/reindex", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.FieldsReindex)
	huma.Register(api, huma.Operation{OperationID: "customDataFieldsDelete", Method: "DELETE", Path: "/api/v1/metafield-definitions/{id}", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.FieldsDelete)
	huma.Register(api, huma.Operation{OperationID: "customDataFieldsGet", Method: "GET", Path: "/api/v1/metafield-definitions/{id}", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.FieldsGet)
	huma.Register(api, huma.Operation{OperationID: "customDataFieldsList", Method: "GET", Path: "/api/v1/metafield-definitions", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.FieldsList)
	huma.Register(api, huma.Operation{OperationID: "customDataEntriesCreate", Method: "POST", Path: "/api/v1/metaobjects", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.EntriesCreate)
	huma.Register(api, huma.Operation{OperationID: "customDataEntriesUpdate", Method: "PATCH", Path: "/api/v1/metaobjects/{id}", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.EntriesUpdate)
	huma.Register(api, huma.Operation{OperationID: "customDataEntriesDelete", Method: "DELETE", Path: "/api/v1/metaobjects/{id}", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.EntriesDelete)
	huma.Register(api, huma.Operation{OperationID: "customDataEntriesGet", Method: "GET", Path: "/api/v1/metaobjects/{id}", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.EntriesGet)
	huma.Register(api, huma.Operation{OperationID: "customDataEntriesList", Method: "GET", Path: "/api/v1/metaobjects", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.EntriesList)
	huma.Register(api, huma.Operation{OperationID: "customDataMetafieldsGet", Method: "GET", Path: "/api/v1/metafields/{owner_type}/{owner_id}", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.MetafieldsGet)
	huma.Register(api, huma.Operation{OperationID: "customDataMetafieldsPatch", Method: "PATCH", Path: "/api/v1/metafields/{owner_type}/{owner_id}", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.MetafieldsPatch)
	huma.Register(api, huma.Operation{OperationID: "customDataReferences", Method: "GET", Path: "/api/v1/custom-data/references", Tags: []string{"custom-data"}, MaxBodyBytes: 300000, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.References)
}

type CompanySaveInput struct {
	Body    customdata.CompanyChange
	RawBody []byte
}

func (h *Handler) CompanySave(ctx context.Context, in *CompanySaveInput) (*output[customdata.CompanyRecord], error) {
	var result customdata.CompanyRecord
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	access, err := identity.Access(ctx)
	if err != nil {
		return nil, err
	}
	err = h.service.SaveCompany(ctx, actor, in.RawBody, &result, access.Can("markets.read"))
	return reply(result, err)
}

func (h *Handler) CompanyList(ctx context.Context, in *customdata.CompanyQuery) (*output[customdata.CompanyPage], error) {
	var result customdata.CompanyPage
	access, err := identity.Access(ctx)
	if err != nil {
		return nil, err
	}
	// The directory requires customers.read. Order totals require a separate grant.
	in.IncludeOrders = access.Can("orders.read")
	err = h.service.Read(ctx, access.StoreID, "companies/list", in, &result)
	return reply(result, err)
}

type CompanyVATInput struct {
	Body struct {
		Country string `json:"country" pattern:"^[A-Za-z]{2}$"`
		TaxID   string `json:"tax_id" minLength:"1" maxLength:"100"`
	}
}
type CompanyVATResult struct {
	Status string `json:"status" enum:"valid,invalid,unavailable,not_applicable"`
}

func (h *Handler) CompanyVAT(ctx context.Context, in *CompanyVATInput) (*output[CompanyVATResult], error) {
	if err := identity.Permit(ctx, "customers.write"); err != nil {
		return nil, err
	}
	return reply(CompanyVATResult{Status: h.service.CheckCompanyVAT(ctx, in.Body.Country, in.Body.TaxID)}, nil)
}
