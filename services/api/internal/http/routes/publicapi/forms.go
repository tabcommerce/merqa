package publicapi

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/forms"
	platformhttp "tabcommerce.io/platform/http"
)

func (h *Handler) RegisterForms(api huma.API, s *forms.Service) {
	h.forms = s
	type formSubmissionPage struct {
		Items []forms.FormSubmission `json:"items"`
	}
	type formOutput struct {
		Body platformhttp.Envelope[formSubmissionPage]
	}
	huma.Register(api, h.operation("integrationListFormSubmissions", "GET", "/forms/{id}/submissions", "forms.read", "List private form submissions"), func(ctx context.Context, in *struct {
		ID     int64 `path:"id" minimum:"1"`
		Before int64 `query:"before_id" minimum:"0"`
		Limit  int32 `query:"limit" default:"25" minimum:"1" maximum:"100"`
	}) (*formOutput, error) {
		rows, err := s.Submissions(ctx, in.ID, in.Before, in.Limit)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, huma.Error404NotFound("Form unavailable")
		}
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("Forms unavailable")
		}
		return &formOutput{platformhttp.Data(formSubmissionPage{rows})}, nil
	})
}
