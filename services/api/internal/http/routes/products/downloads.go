package products

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/upload"
	"tabcommerce.io/domain/downloads"
	platformhttp "tabcommerce.io/platform/http"
)

type digitalForm struct {
	File huma.FormFile `form:"file" contentType:"application/zip,application/x-zip-compressed,application/pdf,application/octet-stream" required:"true"`
}

type digitalInput struct {
	Key     string `header:"X-Merqa-Idempotency-Key" required:"true" format:"uuid"`
	RawBody huma.MultipartFormFiles[digitalForm]
}

type digitalOutput struct {
	Body platformhttp.Envelope[downloads.DigitalFile]
}

type digitalOffers struct {
	Body platformhttp.Envelope[[]downloads.DigitalOffer]
}

func (h *Handler) registerDownloads(api huma.API) {
	receive := func(c huma.Context, next func(huma.Context)) {
		if identity.Permit(c.Context(), "products.write") != nil {
			_ = huma.WriteErr(api, c, 403, "Product write access required")
			return
		}
		upload.Receive(c, next)
	}
	huma.Register(api, huma.Operation{OperationID: "uploadDigitalFile", Method: "POST", Path: "/api/v1/products/digital-files", Tags: []string{"products"}, Summary: "Store a private ZIP or PDF", MaxBodyBytes: downloads.MaxBytes + (1 << 20), DefaultStatus: 201, Middlewares: huma.Middlewares{receive}}, func(ctx context.Context, in *digitalInput) (*digitalOutput, error) {
		f := in.RawBody.Data().File
		defer f.Close()
		key, err := uuid.Parse(in.Key)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("Invalid upload key")
		}
		if f.Size > downloads.MaxBytes {
			return nil, huma.Error413RequestEntityTooLarge("Maximum file size is 32 MiB")
		}
		file, err := h.products.UploadDigital(ctx, key, f.Filename, f, f.Size)
		if errors.Is(err, downloads.ErrInvalid) {
			return nil, huma.Error422UnprocessableEntity("Choose a valid ZIP or PDF and retry with a new key.")
		}
		if err != nil {
			return nil, mapError(err)
		}
		return &digitalOutput{Body: platformhttp.Data(file)}, nil
	})
	huma.Register(api, huma.Operation{OperationID: "getDigitalOffers", Method: "GET", Path: "/api/v1/products/{product_id}/digital-files", Tags: []string{"products"}, Summary: "Read digital product assignments"}, func(ctx context.Context, in *idPath) (*digitalOffers, error) {
		if err := identity.Permit(ctx, "products.read"); err != nil {
			return nil, err
		}
		rows, err := h.products.DigitalOffers(ctx, in.ID)
		if err != nil {
			return nil, mapError(err)
		}
		return &digitalOffers{Body: platformhttp.Data(rows)}, nil
	})
}
