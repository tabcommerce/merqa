package notifications

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/notifications"
	platformhttp "tabcommerce.io/platform/http"
)

type feedbackOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[module.EmailFeedback]
}

func feedbackResult(value module.EmailFeedback, err error) (*feedbackOutput, error) {
	out, err := result(value, err)
	if err != nil {
		return nil, err
	}
	return &feedbackOutput{CacheControl: "private, no-store", Body: out.Body}, nil
}

// Bounces and complaints (notifications.md "Bounces and complaints"): the Resend webhook's signing secret
// and the addresses it reported.
func (h *Handler) registerFeedback(api huma.API) {
	const path = "/api/v1/notifications/email-feedback"
	errs := []int{401, 403, 404, 422, 503}
	huma.Register(api, huma.Operation{OperationID: "getEmailFeedback", Method: "GET", Path: path, Tags: []string{"notifications"}, Errors: errs,
		Summary: "Read the bounce and complaint webhook state and the suppressed addresses"}, func(ctx context.Context, in *struct {
		Search string `query:"search" maxLength:"320" doc:"Only addresses containing this text."`
	}) (*feedbackOutput, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		return feedbackResult(h.service.EmailFeedback(ctx, store, in.Search))
	})
	huma.Register(api, huma.Operation{OperationID: "saveEmailFeedbackWebhook", Method: "PUT", Path: path + "/webhook", Tags: []string{"notifications"}, Errors: errs,
		Summary: "Save or remove the Resend webhook signing secret"}, func(ctx context.Context, in *struct {
		Body module.EmailFeedbackWebhookInput
	}) (*feedbackOutput, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		out, err := h.service.SaveEmailFeedbackWebhook(ctx, store, in.Body)
		if errors.Is(err, module.ErrInvalid) {
			return nil, platformhttp.NewHumaError(422, "email_feedback_secret_invalid", "Enter the signing secret Resend shows for the webhook. It starts with whsec_.",
				platformhttp.ErrorDetail{Field: "body.secret", Message: "Enter the signing secret Resend shows for the webhook. It starts with whsec_."})
		}
		return feedbackResult(out, err)
	})
	huma.Register(api, huma.Operation{OperationID: "removeEmailSuppression", Method: "POST", Path: path + "/suppressions/remove", Tags: []string{"notifications"}, Errors: errs,
		Summary: "Remove an address from the suppression list so the store emails it again"}, func(ctx context.Context, in *struct {
		Body struct {
			Address string `json:"address" minLength:"3" maxLength:"320"`
		}
	}) (*response[struct{}], error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		err = h.service.RemoveSuppression(ctx, store, in.Body.Address)
		if errors.Is(err, module.ErrSuppressionNotFound) {
			return nil, platformhttp.NewHumaError(404, "email_suppression_not_found", err.Error())
		}
		return result(struct{}{}, err)
	})
}
