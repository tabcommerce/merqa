package notifications

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/notifications"
	platformhttp "tabcommerce.io/platform/http"
)

type languageResponse struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[module.TemplateLanguages]
}

func languageResult(doc module.TemplateLanguages, err error) (*languageResponse, error) {
	r, err := result(doc, err)
	if err != nil {
		return nil, err
	}
	return &languageResponse{CacheControl: "private, no-store", Body: r.Body}, nil
}

func languageStore(ctx context.Context) (uuid.UUID, error) {
	if _, ok := identity.Support(ctx); ok {
		return identity.Store(ctx)
	}
	if err := identity.Permit(ctx, "settings.manage"); err != nil {
		return uuid.Nil, err
	}
	return identity.Store(ctx)
}

func (h *Handler) registerLanguages(api huma.API) {
	const path = "/api/v1/notifications/templates/{key}/languages"
	errs := []int{400, 401, 403, 404, 409, 422, 503}
	huma.Register(api, huma.Operation{OperationID: "getNotificationTemplateLanguages", Method: "GET", Path: path, Tags: []string{"notifications"}, Errors: []int{400, 401, 403, 404, 503}}, func(ctx context.Context, in *struct {
		Key string `path:"key"`
	}) (*languageResponse, error) {
		store, err := languageStore(ctx)
		if err != nil {
			return nil, err
		}
		return languageResult(h.service.TemplateLanguages(ctx, store, in.Key))
	})
	huma.Register(api, huma.Operation{OperationID: "saveNotificationLanguage", Method: "PUT", Path: path + "/{language}", Tags: []string{"notifications"}, MaxBodyBytes: 300 << 10, Errors: errs}, func(ctx context.Context, in *struct {
		Key      string `path:"key"`
		Language string `path:"language"`
		Body     module.LanguageTextInput
	}) (*languageResponse, error) {
		store, err := languageStore(ctx)
		if err != nil {
			return nil, err
		}
		return languageResult(h.service.SaveLanguage(ctx, store, in.Key, in.Language, in.Body))
	})
	huma.Register(api, huma.Operation{OperationID: "restoreNotificationLanguage", Method: "POST", Path: path + "/{language}/restore", Tags: []string{"notifications"}, Errors: errs}, func(ctx context.Context, in *struct {
		Key      string `path:"key"`
		Language string `path:"language"`
		Body     struct {
			Revision int64 `json:"revision" minimum:"0"`
		}
	}) (*languageResponse, error) {
		store, err := languageStore(ctx)
		if err != nil {
			return nil, err
		}
		return languageResult(h.service.RestoreLanguage(ctx, store, in.Key, in.Language, in.Body.Revision))
	})
}
