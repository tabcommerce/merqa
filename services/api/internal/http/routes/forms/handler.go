// Package forms exposes private merchant forms and submissions.
package forms

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/forms"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ s *module.Service }

func NewHandler(s *module.Service) *Handler { return &Handler{s} }

type FormIDInput struct {
	ID int64 `path:"form_id" minimum:"1"`
}
type listInput struct {
	Page   int32  `query:"page" default:"1" minimum:"1" maximum:"10000"`
	Status string `query:"status" enum:"active,archived"`
	Search string `query:"q" maxLength:"200"`
	Limit  int32  `query:"per_page" minimum:"1" maximum:"100" default:"25"`
}
type submissionsInput struct {
	FormIDInput
	Page         int32  `query:"page" default:"1" minimum:"1" maximum:"10000"`
	Search       string `query:"q" maxLength:"200"`
	SubmissionID int64  `query:"submission_id" minimum:"0"`
	Limit        int32  `query:"per_page" minimum:"1" maximum:"100" default:"25"`
}
type output[T any] struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[T]
}

func answer[T any](v T, err error) (*output[T], error) {
	if err != nil {
		return nil, mapError(err)
	}
	return &output[T]{"private, no-store", platformhttp.Data(v)}, nil
}
func mapError(err error) error {
	var pe *pgconn.PgError
	switch {
	case errors.Is(err, module.ErrChanged):
		return platformhttp.NewHumaError(409, "form_changed", "Form changed")
	case errors.Is(err, pgx.ErrNoRows):
		return platformhttp.NewHumaError(404, "form_not_found", "Form unavailable")
	case errors.Is(err, module.ErrInvalid):
		return huma.Error422UnprocessableEntity("Invalid definition")
	case errors.As(err, &pe) && pe.Code == "23505":
		return platformhttp.NewHumaError(409, "handle_taken", "Handle already in use")
	default:
		return huma.Error503ServiceUnavailable("Forms unavailable")
	}
}
func (h *Handler) Register(api huma.API) {
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/forms" + path, Summary: summary, Tags: []string{"forms"}, MaxBodyBytes: 65536}
	}
	huma.Register(api, op("listForms", "GET", "", "List form definitions"), func(ctx context.Context, in *listInput) (*output[module.Page[module.MerchantForm]], error) {
		if err := identity.Permit(ctx, "forms.read"); err != nil {
			return nil, err
		}
		return answer(h.s.List(ctx, in.Page, in.Limit, in.Status, in.Search))
	})
	huma.Register(api, op("getForm", "GET", "/{form_id}", "Read a form definition"), func(ctx context.Context, in *FormIDInput) (*output[module.MerchantForm], error) {
		if err := identity.Permit(ctx, "forms.read"); err != nil {
			return nil, err
		}
		return answer(h.s.Get(ctx, in.ID))
	})
	huma.Register(api, op("createForm", "POST", "", "Create a form"), func(ctx context.Context, in *struct {
		Body struct {
			module.FormDefinition
			Key string `json:"idempotency_key" minLength:"8" maxLength:"128"`
		}
	}) (*output[module.MerchantForm], error) {
		if err := identity.Permit(ctx, "forms.write"); err != nil {
			return nil, err
		}
		return answer(h.s.Save(ctx, 0, in.Body.FormDefinition, in.Body.Key, time.Time{}))
	})
	huma.Register(api, op("updateForm", "PUT", "/{form_id}", "Update a form"), func(ctx context.Context, in *struct {
		FormIDInput
		Body struct {
			module.FormDefinition
			Expected time.Time `json:"expected_updated_at"`
		}
	}) (*output[module.MerchantForm], error) {
		if err := identity.Permit(ctx, "forms.write"); err != nil {
			return nil, err
		}
		return answer(h.s.Save(ctx, in.ID, in.Body.FormDefinition, "", in.Body.Expected))
	})
	huma.Register(api, op("deleteForm", "DELETE", "/{form_id}", "Delete a form and its submissions"), func(ctx context.Context, in *struct {
		FormIDInput
		Expected time.Time `query:"expected_updated_at" required:"true"`
	}) (*struct{}, error) {
		if err := identity.Permit(ctx, "forms.write"); err != nil {
			return nil, err
		}
		if err := h.s.Delete(ctx, in.ID, in.Expected); err != nil {
			return nil, mapError(err)
		}
		return nil, nil
	})
	huma.Register(api, op("listFormSubmissions", "GET", "/{form_id}/submissions", "List submissions"), func(ctx context.Context, in *submissionsInput) (*output[module.SubmissionPage], error) {
		if err := identity.Permit(ctx, "forms.read"); err != nil {
			return nil, err
		}
		return answer(h.s.AdminSubmissions(ctx, in.ID, in.SubmissionID, in.Page, in.Limit, in.Search))
	})
	export := op("exportFormSubmissions", "GET", "/{form_id}/submissions/export", "Download submissions as CSV")
	export.Responses = map[string]*huma.Response{"200": {Description: "Submission CSV", Content: map[string]*huma.MediaType{"text/csv": {Schema: &huma.Schema{Type: "string"}}}}}
	huma.Register(api, export, func(ctx context.Context, in *FormIDInput) (*huma.StreamResponse, error) {
		if err := identity.Permit(ctx, "forms.read"); err != nil {
			return nil, err
		}
		if _, err := h.s.Get(ctx, in.ID); err != nil {
			return nil, mapError(err)
		}
		return &huma.StreamResponse{Body: func(c huma.Context) {
			c.SetHeader("Content-Type", "text/csv; charset=utf-8")
			c.SetHeader("Content-Disposition", `attachment; filename="submissions.csv"`)
			c.SetHeader("Cache-Control", "private, no-store")
			if err := h.s.Export(ctx, in.ID, c.BodyWriter()); err != nil {
				panic(http.ErrAbortHandler)
			}
		}}, nil
	})
}
