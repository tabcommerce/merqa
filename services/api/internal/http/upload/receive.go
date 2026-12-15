// Package upload gates multipart parsing after API identity and role middleware.
package upload

import (
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"

	"tabcommerce.io/api/internal/http/wooerr"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/membudget"
)

// Receive releases the parser slot as soon as the form has been spooled.
// Huma reuses this parsed form. Explicitly unlink it on this request copy,
// since the outer net/http request may not see the copy's MultipartForm.
func Receive(ctx huma.Context, next func(huma.Context)) {
	r, w := humachi.Unwrap(ctx)
	release, err := membudget.Store().Receive()
	if err != nil {
		ctx.SetHeader("Retry-After", "1")
		platformhttp.WriteEnvelope(ctx, platformhttp.NewHumaError(429, "rate_limited", err.Error()))
		return
	}
	err = func() error {
		defer release()
		r.Body = http.MaxBytesReader(w, r.Body, ctx.Operation().MaxBodyBytes)
		return r.ParseMultipartForm(8 << 10)
	}()
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			platformhttp.WriteEnvelope(ctx, platformhttp.NewHumaError(413, "upload_too_large", "Upload is too large."))
			return
		}
		platformhttp.WriteEnvelope(ctx, platformhttp.NewHumaError(400, "invalid_upload", "Cannot read upload."))
		return
	}
	next(ctx)
}

// Map includes the same retry interval for decode backpressure and receipt.
func Map(err error) error {
	mapped := wooerr.Map(err)
	var status huma.StatusError
	if errors.As(mapped, &status) && status.GetStatus() == http.StatusTooManyRequests {
		return huma.ErrorWithHeaders(mapped, http.Header{"Retry-After": {"1"}})
	}
	return mapped
}
