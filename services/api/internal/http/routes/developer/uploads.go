package developer

import (
	"context"
	"encoding/json"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"net/http"
	themeroutes "tabcommerce.io/api/internal/http/routes/themes"
	module "tabcommerce.io/api/internal/modules/developer"
	"tabcommerce.io/api/internal/modules/themes"
	platformhttp "tabcommerce.io/platform/http"
)

type prepareUploadInput struct {
	BearerInput
	Body themes.PrepareUpload
}
type uploadInput struct {
	BearerInput
	OperationID uuid.UUID `path:"operation_id"`
}
type uploadBlobInput struct {
	BearerInput
	OperationID uuid.UUID `path:"operation_id"`
	SHA256      string    `path:"sha256" minLength:"64" maxLength:"64" pattern:"^[a-f0-9]{64}$"`
	Body        struct {
		Content []byte `json:"content"`
	}
}
type uploadOutput struct {
	Body platformhttp.Envelope[themes.Upload]
}

func (h *Handler) registerUploads(api huma.API) {
	op := func(id, method, path string, limit int64) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/developer/uploads" + path, Tags: []string{"developer"}, MaxBodyBytes: limit, Errors: []int{401, 403, 404, 409, 410, 422, 429, 503}, Middlewares: huma.Middlewares{func(c huma.Context, next func(huma.Context)) {
			c.SetHeader("Cache-Control", "private, no-store")
			// Huma middleware runs before JSON/base64 decoding. Large bodies
			// authenticate first, then take a store slot and a global slot, so
			// anonymous requests cannot hold capacity. Status/abort remain
			// available even while all large-body slots are occupied.
			if limit > 1024 {
				id, err := h.bearerScope(c.Context(), &BearerInput{Authorization: c.Header("Authorization")}, "theme.write")
				if err != nil {
					writeError(c, err)
					return
				}
				if !h.takeStoreUpload(id.StoreID) {
					c.SetHeader("Retry-After", "1")
					_ = huma.WriteErr(api, c, http.StatusTooManyRequests, "upload capacity is busy")
					return
				}
				defer h.dropStoreUpload(id.StoreID)
				select {
				case h.uploadBodies <- struct{}{}:
					defer func() { <-h.uploadBodies }()
				default:
					c.SetHeader("Retry-After", "1")
					_ = huma.WriteErr(api, c, http.StatusTooManyRequests, "upload capacity is busy")
					return
				}
				c = huma.WithValue(c, uploadIdentity{}, id)
			}

			c.SetHeader("Referrer-Policy", "no-referrer")
			next(c)
		}}}
	}
	huma.Register(api, op("prepareDeveloperUpload", "POST", "", 1<<20), h.prepareUpload)
	huma.Register(api, themeroutes.WithWriteBudget(api, op("putDeveloperUploadBlob", "PUT", "/{operation_id}/blobs/{sha256}", 14<<20)), h.uploadBlob)
	huma.Register(api, op("commitDeveloperUpload", "POST", "/{operation_id}/commit", 1024), h.commitUpload)
	huma.Register(api, op("getDeveloperUpload", "GET", "/{operation_id}", 1024), h.uploadStatus)
	huma.Register(api, op("abortDeveloperUpload", "POST", "/{operation_id}/abort", 1024), h.abortUpload)
}

// uploadIdentity carries the bearer identity the upload middleware checked.
type uploadIdentity struct{}

// uploader is the identity the middleware checked for a large body, or the
// bearer's own theme.write identity.
func (h *Handler) uploader(ctx context.Context, in *BearerInput) (module.Identity, error) {
	if id, ok := ctx.Value(uploadIdentity{}).(module.Identity); ok {
		return id, nil
	}
	return h.bearerScope(ctx, in, "theme.write")
}

// writeError answers from middleware with the handler's error envelope.
func writeError(c huma.Context, err error) {
	status := http.StatusServiceUnavailable
	if e, ok := err.(huma.StatusError); ok {
		status = e.GetStatus()
	} else {
		err = platformhttp.NewHumaError(status, "authorization_unavailable", "Device authorization is temporarily unavailable")
	}
	c.SetHeader("Content-Type", "application/json")
	c.SetStatus(status)
	_ = json.NewEncoder(c.BodyWriter()).Encode(err)
}

func (h *Handler) prepareUpload(ctx context.Context, in *prepareUploadInput) (*uploadOutput, error) {
	id, e := h.uploader(ctx, &in.BearerInput)
	if e != nil {
		return nil, e
	}
	out, e := h.themes.PrepareUpload(themes.WithActor(ctx, id.UserID), id.StoreID, in.Body)
	if e != nil {
		return nil, themeroutes.MapError(e)
	}
	return &uploadOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) uploadBlob(ctx context.Context, in *uploadBlobInput) (*struct{}, error) {
	id, e := h.uploader(ctx, &in.BearerInput)
	if e != nil {
		return nil, e
	}
	if e = h.themes.UploadBlob(ctx, id.StoreID, in.OperationID, in.SHA256, in.Body.Content); e != nil {
		return nil, themeroutes.MapError(e)
	}
	return nil, nil
}
func (h *Handler) commitUpload(ctx context.Context, in *uploadInput) (*uploadOutput, error) {
	id, e := h.bearerScope(ctx, &in.BearerInput, "theme.write")
	if e != nil {
		return nil, e
	}
	out, e := h.themes.CommitUpload(themes.WithActor(ctx, id.UserID), id.StoreID, in.OperationID)
	if e != nil {
		return nil, themeroutes.MapError(e)
	}
	return &uploadOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) uploadStatus(ctx context.Context, in *uploadInput) (*uploadOutput, error) {
	id, e := h.bearerScope(ctx, &in.BearerInput, "theme.write")
	if e != nil {
		return nil, e
	}
	out, e := h.themes.UploadStatus(ctx, id.StoreID, in.OperationID)
	if e != nil {
		return nil, themeroutes.MapError(e)
	}
	return &uploadOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) abortUpload(ctx context.Context, in *uploadInput) (*uploadOutput, error) {
	id, e := h.bearerScope(ctx, &in.BearerInput, "theme.write")
	if e != nil {
		return nil, e
	}
	out, e := h.themes.AbortUpload(ctx, id.StoreID, in.OperationID)
	if e != nil {
		return nil, themeroutes.MapError(e)
	}
	return &uploadOutput{Body: platformhttp.Data(out)}, nil
}

// uploadSlotsPerStore of the global large-body slots one store may hold, so
// one store cannot take them all.
const uploadSlotsPerStore = 2

// takeStoreUpload reserves one of the store's upload slots; dropStoreUpload frees it.
func (h *Handler) takeStoreUpload(store uuid.UUID) bool {
	h.storeUploadsMu.Lock()
	defer h.storeUploadsMu.Unlock()
	if h.storeUploads == nil {
		h.storeUploads = map[uuid.UUID]int{}
	}
	if h.storeUploads[store] >= uploadSlotsPerStore {
		return false
	}
	h.storeUploads[store]++
	return true
}

func (h *Handler) dropStoreUpload(store uuid.UUID) {
	h.storeUploadsMu.Lock()
	defer h.storeUploadsMu.Unlock()
	if h.storeUploads[store]--; h.storeUploads[store] <= 0 {
		delete(h.storeUploads, store)
	}
}
