package bootstrap

import (
	"context"
	"errors"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"tabcommerce.io/jobs/internal/modules/mediacontrol"
	"tabcommerce.io/jobs/internal/modules/mediapublish"
	"tabcommerce.io/jobs/internal/modules/schedule"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/assetstore"
	platformconfig "tabcommerce.io/platform/config"
)

func configuredMediaWorker(sc *svc.ServiceContext) (*mediapublish.Worker, error) {
	stage := mediaObjects("MEDIA_R2_STAGING_")
	public := mediaObjects("MEDIA_R2_PUBLIC_")
	validator := platformconfig.String("MEDIA_PDF_VALIDATOR", "")
	raster := platformconfig.String("MEDIA_RASTER_TOOL", "")
	if !hasMediaObjects(stage) && validator == "" && raster == "" {
		// Native library delivery can use a public bucket without the separate staging pipeline.
		if hasMediaObjects(public) && (httpsOrigin(public.Endpoint) == "" || public.Bucket == "" || public.AccessKeyID == "" || public.SecretAccessKey == "") {
			return nil, errors.New("native media requires complete MEDIA_R2_PUBLIC_* configuration")
		}

		return nil, nil
	}
	for _, objects := range []assetstore.R2{stage, public} {
		endpoint, err := url.Parse(objects.Endpoint)
		if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
			endpoint.Path != "" && endpoint.Path != "/" || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" ||
			objects.Bucket == "" || objects.AccessKeyID == "" || objects.SecretAccessKey == "" {
			return nil, errors.New("media publication requires complete MEDIA_R2_STAGING_* and MEDIA_R2_PUBLIC_* HTTPS bucket configuration")
		}
	}
	if strings.EqualFold(stage.Bucket, public.Bucket) {
		return nil, errors.New("media publication requires separate private staging and public buckets")
	}
	if !filepath.IsAbs(validator) {
		return nil, errors.New("media publication requires an absolute MEDIA_PDF_VALIDATOR executable path")
	}
	if _, err := exec.LookPath(validator); err != nil {
		return nil, errors.New("media publication validator is unavailable")
	}
	if !filepath.IsAbs(raster) {
		return nil, errors.New("media publication requires an absolute MEDIA_RASTER_TOOL executable path")
	}
	if _, err := exec.LookPath(raster); err != nil {
		return nil, errors.New("media raster processor is unavailable")
	}
	worker := &mediapublish.Worker{Stage: stage, Public: public, PDFTool: validator, RasterTool: raster, PublicBase: httpsOrigin(platformconfig.String("MEDIA_PUBLIC_BASE", ""))}
	if sc != nil {
		worker.DB, worker.Now = sc.DB, sc.Now
		worker.Stage.Now, worker.Public.Now = sc.Now, sc.Now
	}
	return worker, nil
}

func hasMediaObjects(objects assetstore.R2) bool {
	return objects.Endpoint != "" || objects.Bucket != "" || objects.AccessKeyID != "" || objects.SecretAccessKey != ""
}

func mediaObjects(prefix string) assetstore.R2 {
	return assetstore.R2{
		Endpoint:        platformconfig.String(prefix+"ENDPOINT", ""),
		Bucket:          platformconfig.String(prefix+"BUCKET", ""),
		AccessKeyID:     platformconfig.String(prefix+"ACCESS_KEY_ID", ""),
		SecretAccessKey: platformconfig.String(prefix+"SECRET_ACCESS_KEY", ""),
	}
}

// configuredMediaControl tells connected stores' Bridges where this instance hosts media; it needs the
// two origins the API serves media under.
func configuredMediaControl(sc *svc.ServiceContext) (*mediacontrol.Service, error) {
	origin := httpsOrigin(platformconfig.String("MEDIA_PUBLIC_BASE", ""))
	api := httpsOrigin(platformconfig.String("MEDIA_API_ORIGIN", ""))
	if origin == "" || api == "" || origin == api {
		return nil, errors.New("media hosting requires distinct HTTPS MEDIA_PUBLIC_BASE and MEDIA_API_ORIGIN origins")
	}
	if sc == nil {
		return nil, nil
	}
	return &mediacontrol.Service{DB: sc.DB, Now: sc.Now}, nil

}

// httpsOrigin normalizes an origin-only HTTPS URL, or returns "" (the same rule as the API's media origins).
func httpsOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Port() != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return ""
	}
	return "https://" + strings.ToLower(u.Host)
}

// validateMedia refuses a half-configured media host at startup instead of at the first upload.
func validateMedia() error {
	publisher, err := configuredMediaWorker(nil)
	if err != nil || publisher == nil {
		return err
	}
	if err := mediapublish.ValidatePDFTool(publisher.PDFTool); err != nil {
		return err
	}
	if err := mediapublish.ValidateRasterTool(publisher.RasterTool); err != nil {
		return err
	}
	_, err = configuredMediaControl(nil)
	return err
}

// mediaJobs publish merchants' uploads and keep each connected store's Bridge told where they are hosted.
func mediaJobs(sc *svc.ServiceContext) []schedule.Job {
	publisher, err := configuredMediaWorker(sc)
	if err != nil || publisher == nil {
		return nil
	}
	jobs := []schedule.Job{{Name: "merchant_media_publish", Every: 5 * time.Second, Timeout: mediapublish.JobTimeout, Run: func(ctx context.Context) {
		if err := publisher.Run(ctx); err != nil {
			sc.Logger.Error("merchant media publication failed", "error", err)
		}
	}}}
	if control, err := configuredMediaControl(sc); err == nil {
		jobs = append(jobs, schedule.Job{Name: "merchant_media_control", Every: 15 * time.Second, Timeout: 2 * time.Minute, Run: func(ctx context.Context) {
			if err := control.Run(ctx); err != nil {
				sc.Logger.Error("merchant media control delivery failed", "error", err)
			}
		}})
	}
	return jobs
}
