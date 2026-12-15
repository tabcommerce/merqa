package externalapps

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/externalapps"
	platformhttp "tabcommerce.io/platform/http"
)

func (h *Handler) registerDirectory(api huma.API) {
	const path = "/api/v1/external-apps/directory"
	huma.Register(api, huma.Operation{
		OperationID: "browseExternalAppDirectory", Method: http.MethodGet, Path: path,
		Summary: "Browse the signed app directory", Tags: []string{"external-apps"}, Errors: []int{401, 403},
	}, h.browseDirectory)
	huma.Register(api, huma.Operation{
		OperationID: "getExternalAppDirectoryIcon", Method: http.MethodGet, Path: path + "/icons/{digest}",
		Summary: "Read a sanitized app icon from the current directory", Tags: []string{"external-apps"}, Errors: []int{401, 403, 404},
		Responses: map[string]*huma.Response{"200": {Description: "Re-encoded PNG icon", Content: map[string]*huma.MediaType{"image/png": {Schema: &huma.Schema{Type: "string", Format: "binary"}}}}},
	}, h.directoryIcon)
}

func (h *Handler) browseDirectory(ctx context.Context, _ *struct{}) (*output[module.DirectoryData], error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	return answer(h.service.BrowseDirectory(ctx, a.UserID))
}

type iconInput struct {
	Digest string `path:"digest"`
}

func (h *Handler) directoryIcon(ctx context.Context, in *iconInput) (*huma.StreamResponse, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	data, err := h.service.DirectoryIcon(ctx, a.UserID, in.Digest)
	if err != nil {
		return nil, mapError(err)
	}
	if len(data) == 0 {
		return nil, platformhttp.NewHumaError(http.StatusNotFound, "not_found", "App icon not found.")
	}
	return iconResponse(data), nil
}

func iconResponse(data []byte) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hc huma.Context) {
		hc.SetHeader("Content-Type", "image/png")
		hc.SetHeader("Cache-Control", "private, no-store")
		hc.SetHeader("X-Content-Type-Options", "nosniff")
		hc.SetStatus(http.StatusOK)
		_, _ = hc.BodyWriter().Write(data)
	}}
}
