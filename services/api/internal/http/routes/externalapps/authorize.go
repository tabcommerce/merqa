package externalapps

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/externalapps"
	"tabcommerce.io/platform/externalapp"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ service *module.Service }

func NewHandler(s *module.Service) *Handler { return &Handler{s} }

type AppLookupRequest struct {
	ClientID string `json:"client_id" maxLength:"4096"`
}
type output[T any] struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[T]
}

func answer[T any](value T, err error) (*output[T], error) {
	if err != nil {
		return nil, mapError(err)
	}
	return &output[T]{"private, no-store", platformhttp.Data(value)}, nil
}
func operation(id, path, summary string) huma.Operation {
	return huma.Operation{Method: "POST", Path: "/api/v1/external-apps/" + path, OperationID: id, Summary: summary,
		Description: "HTTP 422 app_metadata_invalid reports the first error in error.details[0]. " +
			"field is a metadata path (e.g. redirect_uris[0], merqa.app_url) or $ for the document. " +
			"message describes the problem. details.reason is one of " + strings.Join(slices.Sorted(maps.Keys(metadataMessages)), ", ") + ".",
		Tags: []string{"external-apps"}, Errors: []int{401, 403, 409, 422, 429, 503}, MaxBodyBytes: 64 << 10}
}
func (h *Handler) Register(api huma.API) {
	h.registerDirectory(api)
	h.registerApps(api)
	huma.Register(api, operation("lookupExternalApp", "lookup", "Look up an app before opening its site"), h.lookup)
	huma.Register(api, operation("previewExternalAppAuthorization", "authorizations/preview", "Review the app identity and requested permissions"), h.preview)
	huma.Register(api, operation("decideExternalAppAuthorization", "authorizations", "Approve or deny an app authorization"), h.decide)
	// Huma cannot attach nullable tags to object references.
	schemas := api.OpenAPI().Components.Schemas.Map()
	for name, fields := range map[string][]string{"AuthorizationPreview": {"consent", "rejection"}, "AuthorizationConsent": {"current"}} {
		for _, field := range fields {
			props := schemas[name].Properties
			props[field] = &huma.Schema{AnyOf: []*huma.Schema{props[field], {Type: "null"}}}
		}
	}
}
func (h *Handler) lookup(ctx context.Context, in *struct{ Body AppLookupRequest }) (*output[module.AppLookup], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	return answer(h.service.Lookup(ctx, a.UserID, a.StoreID, in.Body.ClientID))
}
func (h *Handler) preview(ctx context.Context, in *struct{ Body module.AuthorizationRequest }) (*output[module.AuthorizationPreview], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	return answer(h.service.Preview(ctx, a.UserID, in.Body))
}
func (h *Handler) decide(ctx context.Context, in *struct{ Body module.AuthorizationDecision }) (*output[module.AuthorizationResult], error) {
	a, e := identity.Actor(ctx)
	if e != nil {
		return nil, e
	}
	return answer(h.service.Decide(ctx, a.UserID, in.Body))
}
func mapError(err error) error {
	switch {
	case errors.Is(err, module.ErrConflict):
		return platformhttp.NewHumaError(409, "external_app_conflict", err.Error())
	case errors.Is(err, module.ErrNotFound):
		return platformhttp.NewHumaError(404, "external_app_not_found", err.Error())
	case errors.Is(err, module.ErrScopes):
		return platformhttp.NewHumaError(422, "external_app_scopes", err.Error())
	case errors.Is(err, module.ErrUninstalled):
		return platformhttp.NewHumaError(409, "external_app_uninstalled", err.Error())
	case errors.Is(err, module.ErrOwner):
		return platformhttp.NewHumaError(403, "owner_required", err.Error())
	case errors.Is(err, externalapp.ErrClientID):
		return platformhttp.NewHumaError(422, "invalid_client_id", err.Error())
	case errors.Is(err, module.ErrRedirect):
		return platformhttp.NewHumaError(422, "redirect_uri_not_registered", err.Error())
	case errors.Is(err, module.ErrNamespace):
		return platformhttp.NewHumaError(409, "namespace_taken", err.Error())
	case errors.Is(err, module.ErrHandle):
		return platformhttp.NewHumaError(409, "app_handle_changed", err.Error())
	case errors.Is(err, module.ErrPurging):
		return platformhttp.NewHumaError(409, "app_data_purging", err.Error())
	case errors.Is(err, module.ErrLimit):
		return platformhttp.NewHumaError(409, "app_limit", err.Error())
	case errors.Is(err, module.ErrChanged):
		return platformhttp.NewHumaError(409, "manifest_changed", err.Error())
	case errors.Is(err, module.ErrRateLimited):
		return huma.ErrorWithHeaders(platformhttp.NewHumaError(429, "app_metadata_throttled", err.Error()), http.Header{"Retry-After": {"60"}})
	case errors.Is(err, module.ErrBusy):
		return huma.ErrorWithHeaders(platformhttp.NewHumaError(429, "authorization_busy", err.Error()), http.Header{"Retry-After": {"300"}})
	case errors.Is(err, externalapp.ErrManifest), errors.Is(err, module.ErrContentType), errors.Is(err, module.ErrSize):
		return platformhttp.NewHumaError(422, "app_metadata_invalid", "Invalid app metadata", metadataDetail(err))
	case errors.Is(err, module.ErrFetch):
		return platformhttp.NewHumaError(422, "app_metadata_unreachable", "Could not fetch the app metadata")
	}
	return err
}

var metadataMessages = map[string]string{
	"invalid_json":         "Expected valid UTF-8 JSON with unique keys.",
	"invalid_content_type": "Expected application/json.",
	"too_long":             "The value exceeds the length limit.",
	"invalid_type":         "Unexpected JSON type.",
	"missing":              "A required value is missing or empty.",
	"invalid_format":       "The value has an invalid format.",
	"mismatch":             "The client ID must match the metadata URL exactly.",
	"unsupported":          "The value is not supported.",
	"duplicate":            "Each scope must appear only once.",
	"too_many":             "At most five entries are allowed.",
	"invalid_url":          "Expected a valid URL without credentials or a fragment.",
	"not_https":            "The URL must use HTTPS.",
	"host_mismatch":        "The host must match the client ID host.",
	"invalid_host":         "Expected a lowercase DNS hostname.",
}

func metadataDetail(err error) platformhttp.ErrorDetail {
	field, reason := "$", "invalid_json"
	var problem *externalapp.ManifestError
	switch {
	case errors.As(err, &problem):
		field, reason = problem.Field, problem.Reason
	case errors.Is(err, module.ErrContentType):
		reason = "invalid_content_type"
	case errors.Is(err, module.ErrSize):
		reason = "too_long"
	}
	message := metadataMessages[reason]
	if reason == "too_long" {
		switch field {
		case "$":
			message = "App metadata exceeds 32 KiB."
		case "client_name":
			message = "Use at most 80 characters."
		case "merqa.handle":
			message = "Use at most 32 characters."
		}
	}
	return platformhttp.ErrorDetail{Field: field, Message: message, Details: map[string]any{"reason": reason}}
}
