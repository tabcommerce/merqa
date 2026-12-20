package content

import (
	"context"
	"errors"
	"os"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/media"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

var (
	ErrMediaManaged              = errors.New("media storage is managed by the deployment")
	ErrMediaHostingUnavailable   = errors.New("hosted media is unavailable")
	ErrMediaSubscriptionRequired = errors.New("hosted media requires a paid allowance")
	// ErrMediaModeUnavailable refuses merchant-owned storage and CDN settings where the
	// platform offers hosted media: there, files come from WordPress or the platform mirror.
	ErrMediaModeUnavailable = errors.New("invalid media storage settings")
)

type MediaHosting struct {
	StoreID    uuid.UUID `json:"store_id"`
	APIOrigin  string    `json:"api_origin"`
	PublicBase string    `json:"public_base"`
}

type MediaConfig struct {
	PathStyle  *bool  `json:"path_style,omitempty"`
	Mode       string `json:"mode"`
	Endpoint   string `json:"endpoint"`
	Region     string `json:"region"`
	Bucket     string `json:"bucket"`
	Prefix     string `json:"prefix"`
	PublicBase string `json:"public_base"`
	CDNBase    string `json:"cdn_base"`
}
type MediaSettings struct {
	StorageManaged bool `json:"storage_managed"`
	CDNManaged     bool `json:"cdn_managed"`
	MediaConfig
	Version           string        `json:"version"`
	CredentialsSet    bool          `json:"credentials_set"`
	Pending           int           `json:"pending"`
	Failed            int           `json:"failed"`
	SchedulerExternal bool          `json:"scheduler_external"`
	PlatformAvailable bool          `json:"platform_available"`
	PlatformOptOut    bool          `json:"platform_opt_out"`
	HostingOffered    bool          `json:"hosting_offered"`
	UsageBytes        int64         `json:"usage_bytes"`
	QuotaBytes        int64         `json:"quota_bytes"`
	Backfill          MediaBackfill `json:"backfill"`
}

type MediaBackfill struct {
	State   string `json:"state" enum:"idle,copying,active,failed"`
	Scanned int64  `json:"scanned" minimum:"0"`
	Queued  int64  `json:"queued" minimum:"0"`
}
type MediaMutation struct {
	MediaConfig
	ExpectedVersion string        `json:"expected_version"`
	IdempotencyKey  string        `json:"idempotency_key"`
	AccessKey       string        `json:"access_key"`
	SecretKey       string        `json:"secret_key"`
	Platform        *MediaHosting `json:"platform,omitempty"`
}

func (s *Service) MediaSettings(ctx context.Context, store uuid.UUID) (MediaSettings, error) {
	out := MediaSettings{StorageManaged: os.Getenv("MERQA_MANAGED_MEDIA") == "1", CDNManaged: os.Getenv("MERQA_HOST_PURGE_URL") != "", MediaConfig: MediaConfig{Mode: "local"}, Backfill: MediaBackfill{State: "idle"}}
	if l := s.deps.Library; l != nil {
		out.PublicBase = l.PublicBase
		if l.Objects != nil {
			out.Mode = "platform_r2"
			out.CDNBase = l.PublicBase
			out.HostingOffered = true
			out.PlatformAvailable = true
			out.CredentialsSet = true
		}
	}
	out.Version = uuid.Nil.String()
	view, err := (media.Storage{DB: s.deps.DB}).Get(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return MediaSettings{}, err
	}
	if err == nil {
		out.Version = view.Revision.String()
		out.Backfill = MediaBackfill{State: view.State, Scanned: view.Scanned, Queued: view.Queued}
		if view.Backend == "s3" {
			out.MediaConfig = MediaConfig{Mode: "s3", Endpoint: view.Endpoint, Region: view.Region, Bucket: view.Bucket, PublicBase: view.PublicBase, Prefix: "media/" + store.String() + "/", PathStyle: &view.PathStyle}
			out.CredentialsSet = true
		}
		if view.State == "failed" {
			out.Failed = 1
		}
	}
	out.UsageBytes, err = sqlc.New(s.deps.DB).NativeMediaUsage(ctx)
	return out, err
}

func (s *Service) ChangeMediaSettings(ctx context.Context, a audit.Actor, action string, in MediaMutation) (MediaSettings, error) {
	if os.Getenv("MERQA_MANAGED_MEDIA") == "1" {
		return MediaSettings{}, ErrMediaManaged
	}
	out, err := s.MediaSettings(ctx, a.StoreID)
	if err != nil {
		return MediaSettings{}, err
	}
	if in.ExpectedVersion != out.Version {
		return out, &adminerr.ConflictError{}
	}
	switch action {
	case "test", "save":
		l := s.deps.Library
		if l == nil || l.Key == nil {
			return out, ErrMediaModeUnavailable
		}
		storage, e := l.Storage(ctx, a.StoreID)
		if e != nil {
			return out, e
		}
		expected, e := uuid.Parse(out.Version)
		if e != nil {
			return out, e
		}
		pathStyle := in.PathStyle == nil || *in.PathStyle
		switch {
		case in.Mode == "default" && action == "save" && pathStyle && in.Endpoint == "" && in.Region == "" && in.Bucket == "" && in.PublicBase == "" && in.Prefix == "" && in.CDNBase == "" && in.SecretKey == "" && in.AccessKey == "":
			_, err = storage.RestoreDefault(ctx, expected, l)
		case in.Mode == "s3" && in.Prefix == "" && in.CDNBase == "":
			c := assetstore.S3Config{Endpoint: in.Endpoint, Region: in.Region, Bucket: in.Bucket, PublicBase: in.PublicBase, PathStyle: pathStyle}
			if action == "test" {
				err = storage.Test(ctx, c, in.AccessKey, in.SecretKey)
			} else {
				_, err = storage.Save(ctx, expected, c, in.AccessKey, in.SecretKey)
			}
		default:
			err = ErrMediaModeUnavailable
		}
		if err == nil && action == "save" {
			out, err = s.MediaSettings(ctx, a.StoreID)
		}
	default:
		err = ErrMediaModeUnavailable
	}
	if s.deps.Audit != nil {
		s.deps.Audit.Record(ctx, a, audit.Write{Action: "media." + action, ResourceType: "media_settings", After: map[string]string{"version": out.Version}}, err)
	}
	return out, err
}
