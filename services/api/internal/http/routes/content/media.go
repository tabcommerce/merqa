package content

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	module "tabcommerce.io/api/internal/modules/content"
	platformhttp "tabcommerce.io/platform/http"
)

type MediaConfig struct {
	PathStyle  *bool  `json:"path_style,omitempty"`
	Mode       string `json:"mode" enum:"local,s3,platform_r2,default"`
	Endpoint   string `json:"endpoint" maxLength:"2048"`
	Region     string `json:"region" maxLength:"40"`
	Bucket     string `json:"bucket" maxLength:"63"`
	Prefix     string `json:"prefix" maxLength:"151"`
	PublicBase string `json:"public_base" maxLength:"2048"`
	CDNBase    string `json:"cdn_base" maxLength:"2048"`
}
type MediaSettings struct {
	StorageManaged bool `json:"storage_managed,omitempty"`
	CDNManaged     bool `json:"cdn_managed,omitempty"`
	MediaConfig
	Version           string               `json:"version"`
	CredentialsSet    bool                 `json:"credentials_set"`
	Pending           int                  `json:"pending"`
	Failed            int                  `json:"failed"`
	SchedulerExternal bool                 `json:"scheduler_external" doc:"WordPress runs no scheduled tasks (its earliest WP-Cron event is over 15 minutes late), so media does not process; DISABLE_WP_CRON alone does not set it."`
	PlatformAvailable bool                 `json:"platform_available" doc:"This store's plan includes the platform media CDN."`
	PlatformOptOut    bool                 `json:"platform_opt_out" doc:"The merchant chose WordPress delivery; paid renewals keep that choice."`
	HostingOffered    bool                 `json:"hosting_offered" doc:"The platform offers hosted media here; merchant storage and CDN fields are then unavailable."`
	UsageBytes        int64                `json:"usage_bytes" minimum:"0"`
	QuotaBytes        int64                `json:"quota_bytes" minimum:"0"`
	Backfill          module.MediaBackfill `json:"backfill"`
}
type MediaSettingsMutation struct {
	MediaConfig
	ExpectedVersion string `json:"expected_version" minLength:"1" maxLength:"64"`
	IdempotencyKey  string `json:"idempotency_key,omitempty" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$"`
	AccessKey       string `json:"access_key,omitempty" maxLength:"512" writeOnly:"true"`
	SecretKey       string `json:"secret_key,omitempty" maxLength:"512" writeOnly:"true"`
}
type mediaOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[MediaSettings]
}

func mediaResult(out module.MediaSettings, err error) (*mediaOutput, error) {
	if err != nil {
		if errors.Is(err, module.ErrMediaManaged) {
			return nil, platformhttp.NewHumaError(403, "media_settings_forbidden", err.Error())
		}
		if errors.Is(err, module.ErrMediaSubscriptionRequired) {
			return nil, platformhttp.NewHumaError(http.StatusPaymentRequired, "subscription_required", err.Error())
		}
		if errors.Is(err, module.ErrMediaModeUnavailable) {
			return nil, platformhttp.NewHumaError(http.StatusUnprocessableEntity, "media_mode_unavailable", err.Error())
		}
		if errors.Is(err, module.ErrMediaHostingUnavailable) {
			return nil, platformhttp.NewHumaError(http.StatusServiceUnavailable, "media_hosting_unavailable", err.Error())
		}
		var upstream *adminerr.Error
		if errors.As(err, &upstream) && upstream.Status == 422 {
			if upstream.Code == "" {
				return nil, platformhttp.NewHumaError(422, "media_mode_unavailable", upstream.Message)
			}
			return nil, platformhttp.NewHumaError(422, upstream.Code, upstream.Message)
		}
		var conflict *adminerr.ConflictError
		if errors.As(err, &conflict) {
			return nil, platformhttp.NewHumaError(409, "edit_conflict", "Media storage settings changed.")
		}
		if errors.As(err, &upstream) && upstream.Status == http.StatusConflict {
			return nil, platformhttp.NewHumaError(http.StatusConflict, "edit_conflict", upstream.Message)
		}
		return nil, wooerr.Map(err)
	}
	if out.Backfill.State == "" {
		out.Backfill.State = "idle"
	}
	return &mediaOutput{CacheControl: "private, no-store", Body: platformhttp.Data(MediaSettings{StorageManaged: out.StorageManaged, CDNManaged: out.CDNManaged, MediaConfig: MediaConfig(out.MediaConfig), Version: out.Version, CredentialsSet: out.CredentialsSet, Pending: out.Pending, Failed: out.Failed, SchedulerExternal: out.SchedulerExternal, PlatformAvailable: out.PlatformAvailable, PlatformOptOut: out.PlatformOptOut, HostingOffered: out.HostingOffered, UsageBytes: out.UsageBytes, QuotaBytes: out.QuotaBytes, Backfill: out.Backfill})}, nil
}
func (h *Handler) registerMedia(api huma.API) {
	h.registerMediaReviews(api)
	errs := []int{400, 401, 402, 403, 409, 422, 502, 503, 504}
	huma.Register(api, huma.Operation{OperationID: "getMediaSettings", Method: "GET", Path: "/api/v1/media-settings", Tags: []string{"settings"}, Errors: errs, Summary: "Read merchant-owned media settings without credentials"}, func(ctx context.Context, _ *struct{}) (*mediaOutput, error) {
		store, e := identity.Store(ctx)
		if e != nil {
			return nil, e
		}
		return mediaResult(h.service.MediaSettings(ctx, store))
	})
	huma.Register(api, huma.Operation{OperationID: "changeMediaSettings", Method: "POST", Path: "/api/v1/media-settings/{action}", Tags: []string{"settings"}, Errors: errs, Summary: "Test or save merchant media storage and start a verified copy"}, func(ctx context.Context, in *struct {
		Action string `path:"action" enum:"save,test"`
		Body   MediaSettingsMutation
	}) (*mediaOutput, error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		body := in.Body
		return mediaResult(h.service.ChangeMediaSettings(ctx, actor, in.Action, module.MediaMutation{
			MediaConfig:     module.MediaConfig(body.MediaConfig),
			ExpectedVersion: body.ExpectedVersion,
			IdempotencyKey:  body.IdempotencyKey,
			AccessKey:       body.AccessKey,
			SecretKey:       body.SecretKey,
		}))
	})
}
