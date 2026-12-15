package stores

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/themes"
	platformhttp "tabcommerce.io/platform/http"
)

// maxConcurrentExports bounds the theme libraries this process reads and
// streams at once (each up to 64 MiB of unique content).
const maxConcurrentExports = 2

func (h *Handler) registerExport(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "exportStoreConfiguration", Method: http.MethodGet, Path: "/api/v1/store/export",
		Summary: "Export store configuration and saved themes without platform credentials", Tags: []string{"stores"},
		Errors: []int{http.StatusNotFound, http.StatusConflict, http.StatusRequestEntityTooLarge, http.StatusTooManyRequests},
		Responses: map[string]*huma.Response{
			"200": {
				Description: "ZIP with store.json and themes.zip; platform secrets excluded",
				Content:     map[string]*huma.MediaType{"application/zip": {Schema: &huma.Schema{Type: "string", Format: "binary"}}},
			},
		},
	}, h.export)
}

func (h *Handler) export(ctx context.Context, _ *struct{}) (*huma.StreamResponse, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	if _, busy := h.exporting.LoadOrStore(store, struct{}{}); busy {
		return nil, platformhttp.NewHumaError(http.StatusTooManyRequests, "export_in_progress", "An export of this store is still running. Try again when it finishes.")
	}
	select {
	case h.exports <- struct{}{}:
	default:
		h.exporting.Delete(store)
		return nil, platformhttp.NewHumaError(http.StatusTooManyRequests, "export_busy", "Other exports are running. Try again in a moment.")
	}
	release := func() {
		<-h.exports
		h.exporting.Delete(store)
	}
	write, err := h.stores.Export(ctx, store)
	if err != nil {
		release()
		if errors.Is(err, themes.ErrExportTooLarge) {
			return nil, platformhttp.NewHumaError(http.StatusRequestEntityTooLarge, "export_too_large", "Your themes are too large to export in one file.")
		}
		if errors.Is(err, themes.ErrExportIncomplete) {
			return nil, platformhttp.NewHumaError(http.StatusConflict, "export_incomplete", "Some theme files are missing, so the archive can't be built.")
		}
		return nil, mapError(err)
	}
	return &huma.StreamResponse{Body: func(hc huma.Context) {
		defer release()
		hc.SetHeader("Content-Type", "application/zip")
		hc.SetHeader("Content-Disposition", `attachment; filename="store-`+store.String()+`.zip"`)
		hc.SetHeader("Cache-Control", "private, no-store")
		hc.SetHeader("X-Content-Type-Options", "nosniff")
		hc.SetStatus(http.StatusOK)
		if err := write(hc.Context(), hc.BodyWriter()); err != nil {
			// The status is sent: abort the connection so the client sees a
			// failed download, not a short archive that looks complete.
			h.logger.ErrorContext(hc.Context(), "store export failed mid-stream", "store_id", store, "error", err)
			panic(http.ErrAbortHandler)
		}
	}}, nil
}
