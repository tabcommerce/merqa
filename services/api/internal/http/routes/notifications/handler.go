package notifications

import (
	"context"
	"errors"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"net/url"
	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/notifications"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ service *module.Service }

func NewHandler(s *module.Service) *Handler { return &Handler{s} }

type deliveriesOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[[]module.NotificationDelivery]
}

type response[T any] struct{ Body platformhttp.Envelope[T] }

func result[T any](value T, err error) (*response[T], error) {
	if err != nil {
		switch {
		case errors.Is(err, module.ErrManaged):
			return nil, platformhttp.NewHumaError(403, "notification_settings_forbidden", err.Error())
		case errors.Is(err, module.ErrLanguageKey):
			return nil, platformhttp.NewHumaError(404, "notification_template_not_found", err.Error())
		case errors.Is(err, module.ErrConflict):
			return nil, platformhttp.NewHumaError(409, "notification_conflict", err.Error())
		case errors.Is(err, module.ErrInvalid):
			return nil, platformhttp.NewHumaError(422, "notification_invalid", err.Error())
		case errors.Is(err, module.ErrProviderRequired):
			return nil, platformhttp.NewHumaError(409, "provider_required", err.Error())
		case errors.Is(err, module.ErrNoOrder):
			return nil, platformhttp.NewHumaError(404, "notification_no_order", "There is no such order in this store.")
		default:
			return nil, platformhttp.NewHumaError(503, "notification_unavailable", "Notification service is unavailable")
		}
	}
	return &response[T]{Body: platformhttp.Data(value)}, nil
}
func (h *Handler) Register(api huma.API) {
	h.registerDeliverability(api)
	h.registerLanguages(api)
	h.registerFeedback(api)
	huma.Register(api, huma.Operation{OperationID: "getNotificationSettings", Method: "GET", Path: "/api/v1/notifications/settings", Tags: []string{"notifications"}}, func(ctx context.Context, _ *struct{}) (*response[module.NotificationSettings], error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		return result(h.service.Settings(ctx, store))
	})
	huma.Register(api, huma.Operation{OperationID: "saveNotificationSettings", Method: "PUT", Path: "/api/v1/notifications/settings", Tags: []string{"notifications"}}, func(ctx context.Context, in *struct {
		Body module.NotificationSettingsInput
	}) (*response[module.NotificationSettings], error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		return result(h.service.SaveSettings(ctx, store, in.Body))
	})
	huma.Register(api, huma.Operation{OperationID: "listNotificationTemplates", Method: "GET", Path: "/api/v1/notifications/templates", Tags: []string{"notifications"}}, func(ctx context.Context, _ *struct{}) (*response[[]module.NotificationTemplate], error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		return result(h.service.Templates(ctx, store))
	})
	huma.Register(api, huma.Operation{OperationID: "saveNotificationTemplate", Method: "PUT", Path: "/api/v1/notifications/templates/{key}", Tags: []string{"notifications"}, MaxBodyBytes: 300 << 10}, func(ctx context.Context, in *struct {
		Key  string `path:"key"`
		Body module.NotificationTemplateInput
	}) (*response[module.NotificationTemplate], error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		if in.Key != in.Body.Template.Key {
			return result(module.NotificationTemplate{}, module.ErrInvalid)
		}
		return result(h.service.SaveTemplate(ctx, store, in.Body))
	})
	huma.Register(api, huma.Operation{OperationID: "previewNotificationTemplate", Method: "POST", Path: "/api/v1/notifications/preview", Tags: []string{"notifications"}, MaxBodyBytes: 300 << 10}, func(ctx context.Context, in *struct{ Body module.PreviewInput }) (*response[module.RenderedEmail], error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		out, err := h.service.Preview(ctx, store, in.Body)
		return result(out, err)
	})
	huma.Register(api, huma.Operation{OperationID: "sendTestNotification", Method: "POST", Path: "/api/v1/notifications/test", Tags: []string{"notifications"}, MaxBodyBytes: 300 << 10,
		Description: "Sends the template, as edited, to one address through the store's email provider, with the chosen order's context for order emails (notifications.md \"Test emails\"). Nothing is stored."}, func(ctx context.Context, in *struct {
		Origin string `header:"Origin"`
		Body   module.TestInput
	}) (*response[module.TestResult], error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		in.Body.StaffID, err = identity.User(ctx)
		if err != nil {
			return nil, err
		}
		// Staff links in the email point at this admin when the request comes from one.
		origin := ""
		if u, err := url.Parse(in.Origin); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.Path == "" {
			origin = in.Origin
		}
		return result(h.service.SendTest(ctx, store, origin, in.Body))
	})
	huma.Register(api, huma.Operation{OperationID: "listNotificationDeliveries", Method: "GET", Path: "/api/v1/notifications/deliveries", Tags: []string{"notifications"}}, func(ctx context.Context, in *struct {
		RetryableOrderEmails bool `query:"retryable_order_emails" doc:"List only confirmed failed order emails, before applying the 100-row limit."`
	}) (*deliveriesOutput, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		rows, err := result(h.service.Deliveries(ctx, store, in.RetryableOrderEmails))
		if err != nil {
			return nil, err
		}
		return &deliveriesOutput{CacheControl: "private, no-store", Body: rows.Body}, nil
	})
	huma.Register(api, huma.Operation{OperationID: "resolveNotificationDelivery", Method: "POST", Path: "/api/v1/notifications/deliveries/{id}/resolve", Tags: []string{"notifications"}}, func(ctx context.Context, in *struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			State string `json:"state" enum:"accepted,skipped,pending"`
		}
	}) (*response[struct{}], error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		return result(struct{}{}, h.service.Resolve(ctx, store, in.ID, in.Body.State))
	})
}
