package forms

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/storefront/internal/modules/forms"
)

//go:embed form.js
var builtInFormScript []byte

func registerIntake(r chi.Router, api huma.API, s *forms.Service, failure func(error) error) {
	r.Get("/__merqa/form.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(builtInFormScript)
	})
	r.Get("/api/storefront/v1/forms/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		var d forms.Definition
		var err error
		if raw := chi.URLParam(r, "id"); raw == "contact" {
			d, err = s.ContactDefinition(r.Context(), r.Host)
		} else {
			id, parseErr := strconv.ParseInt(raw, 10, 64)
			if parseErr != nil || id < 1 {
				http.NotFound(w, r)
				return
			}
			d, err = s.Definition(r.Context(), r.Host, id)
		}
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				http.NotFound(w, r)
			} else {
				http.Error(w, "Unavailable", 503)
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(platformhttp.Data(d))
	})
	huma.Register(api, huma.Operation{OperationID: "submitStorefrontForm", Method: "POST", Path: "/api/storefront/v1/forms/{id}/submissions", MaxBodyBytes: 65536}, func(ctx context.Context, in *struct {
		ID   int64 `path:"id" minimum:"1"`
		Body forms.Submission
	}) (*output[map[string]string], error) {
		q := ctx.Value(requestKey{}).(request)
		err := s.Submit(ctx, q.host, q.shopper.IP, in.ID, in.Body)
		return intakeResult(err, failure)
	})
	huma.Register(api, huma.Operation{OperationID: "submitStorefrontContact", Method: "POST", Path: "/api/storefront/v1/forms/contact", MaxBodyBytes: 65536}, func(ctx context.Context, in *struct{ Body forms.ContactInput }) (*output[map[string]string], error) {
		q := ctx.Value(requestKey{}).(request)
		return intakeResult(s.Contact(ctx, q.host, q.shopper.IP, in.Body), failure)
	})
}
func intakeResult(err error, failure func(error) error) (*output[map[string]string], error) {
	var pe *pgconn.PgError
	switch {
	case errors.As(err, &pe) && pe.Code == "23505":
		return nil, huma.Error409Conflict("Submission key already used")
	case errors.Is(err, forms.ErrStale):
		return nil, huma.Error409Conflict("This form has changed. Refresh the page and try again.")
	case errors.Is(err, forms.ErrRefused):
		return nil, huma.Error403Forbidden("Submission refused")
	case errors.Is(err, forms.ErrInvalid):
		return nil, huma.Error422UnprocessableEntity("Invalid field values")
	case errors.Is(err, pgx.ErrNoRows):
		return nil, huma.Error404NotFound("Form unavailable")
	case err != nil:
		return nil, failure(err)
	}
	return &output[map[string]string]{Body: platformhttp.Data(map[string]string{"state": "received"})}, nil
}
