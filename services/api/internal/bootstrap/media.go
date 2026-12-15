package bootstrap

import (
	"context"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/reviews"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/assetstore"
)

// Hosted merchant media (merchant-media.md) is on with its whole configuration group (svc.MediaConfig).
// The store's allowance is the instance's MEDIA_QUOTA_BYTES.
func init() {
	composition.Configure = append(composition.Configure, func(sc *svc.ServiceContext, options *modules.Options) {
		origin := mediaHTTPSOrigin(sc.Config.Media.APIOrigin)
		public := mediaHTTPSOrigin(sc.Config.Media.PublicBase)
		if sc.DB == nil || origin == "" || public == "" || origin == public || !hasMediaStage(sc) {
			return
		}
		options.MediaHosting = func(ctx context.Context, store uuid.UUID) (content.MediaHosting, error) {
			allowed, err := mediaWritesAllowed(ctx, sc, store)
			if err != nil {
				return content.MediaHosting{}, err
			}
			if !allowed {
				return content.MediaHosting{}, content.ErrMediaSubscriptionRequired
			}
			return content.MediaHosting{StoreID: store, APIOrigin: origin, PublicBase: public}, nil
		}
		options.MediaUsage = func(ctx context.Context, store uuid.UUID) (int64, int64, error) {
			used, err := sqlc.New(sc.DB).MerchantMediaUsageBytes(ctx)
			return used, sc.Config.MediaQuota(), err
		}
	})
}

func mediaWritesAllowed(ctx context.Context, sc *svc.ServiceContext, store uuid.UUID) (bool, error) {
	return sqlc.New(sc.DB).MerchantMediaAllowsWrites(ctx)
}

func mediaStage(sc *svc.ServiceContext) assetstore.R2 {
	stage := sc.Config.Media.Stage
	return assetstore.R2{
		Endpoint:        stage.Endpoint,
		Bucket:          stage.Bucket,
		AccessKeyID:     stage.AccessKeyID,
		SecretAccessKey: stage.SecretAccessKey,
		Now:             sc.Now,
	}
}

func hasMediaStage(sc *svc.ServiceContext) bool {
	stage := mediaStage(sc)
	return mediaHTTPSOrigin(stage.Endpoint) != "" && stage.Bucket != "" && stage.AccessKeyID != "" && stage.SecretAccessKey != ""
}

// The Reviews composition root supplies the dedicated private staging bucket.
func reviewMediaIssuer(sc *svc.ServiceContext, privateStage assetstore.R2) reviews.MediaIssuer {
	quota := sc.Config.MediaQuota()
	return reviews.MediaIssuer{
		DB: sc.DB, Now: sc.Now, Stage: privateStage,
		Quota:   func(context.Context, uuid.UUID) (int64, error) { return quota, nil },
		TxLimit: func(context.Context, pgx.Tx, uuid.UUID) (int64, error) { return quota, nil },
	}
}

func mediaHTTPSOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Port() != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return ""
	}
	return "https://" + strings.ToLower(u.Host)
}
