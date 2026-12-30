package bootstrap

import (
	"context"
	"os"
	"tabcommerce.io/platform/assetstore"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/customdata"
	"tabcommerce.io/domain/support"
	"tabcommerce.io/domain/supportwake"

	"tabcommerce.io/jobs/internal/modules/auditretention"
	"tabcommerce.io/jobs/internal/modules/dataretention"
	"tabcommerce.io/jobs/internal/modules/enrollment"
	"tabcommerce.io/jobs/internal/modules/eventquarantine"
	"tabcommerce.io/jobs/internal/modules/feeds"
	"tabcommerce.io/jobs/internal/modules/fxsync"

	"tabcommerce.io/jobs/internal/modules/reviews"
	"tabcommerce.io/jobs/internal/modules/schedule"
	"tabcommerce.io/jobs/internal/modules/sessions"
	"tabcommerce.io/jobs/internal/modules/storeexit"
	"tabcommerce.io/jobs/internal/modules/storejobs"
	"tabcommerce.io/jobs/internal/modules/themegc"
	"tabcommerce.io/jobs/internal/modules/themepublish"
	"tabcommerce.io/jobs/internal/modules/themesnapshots"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/jobs/internal/svc"
	platformconfig "tabcommerce.io/platform/config"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/fxrates"
	"tabcommerce.io/platform/themecover"
)

// NewJobs builds the periodic jobs and the scheduler that runs them.
func NewJobs(sc *svc.ServiceContext) (*schedule.Service, []schedule.Job, *storejobs.Service) {
	queries := sqlc.New(sc.DB)
	storeConcurrency := sc.Config.StoreConcurrency
	if storeConcurrency < 1 {
		storeConcurrency = svc.DefaultStoreConcurrency(sc.Config.Postgres.MaxConns)
	}
	deps := storejobs.Deps{
		Queries: queries,
		Logger:  sc.Logger, Concurrency: storeConcurrency, Now: sc.Now,
	}
	stores := storejobs.New(deps)
	var jobs []schedule.Job
	receivers := supportwake.New(sc.DB, sc.SealingKey)
	inbox := support.New(sc.DB, sc.Config.AssetsDir)
	delivery := appDelivery(sc)
	var publish support.DutyPublisher
	if delivery != nil {
		publish = delivery.QueueSupportAlert
	}
	jobs = append(jobs, schedule.Job{Name: "support_wake", Every: time.Second, Timeout: time.Minute, Run: func(ctx context.Context) {
		if err := receivers.Run(ctx); err != nil {
			sc.Logger.Error("support wake sweep incomplete", "error", err)
		}
	}})
	jobs = append(jobs, schedule.Job{Name: "support_duty", Every: time.Minute, Timeout: time.Minute, Run: func(ctx context.Context) {
		if err := inbox.CheckDuty(ctx, publish); err != nil {
			sc.Logger.Error("support duty sweep incomplete", "error", err)
		}
	}})
	jobs = append(jobs, schedule.Job{Name: "support_cleanup", Every: time.Minute, Timeout: time.Minute, Run: func(ctx context.Context) {
		if err := inbox.Rollup(ctx); err != nil {
			sc.Logger.Error("support reporting sweep incomplete", "error", err)
		}
		if err := inbox.Cleanup(ctx); err != nil {
			sc.Logger.Error("support retention sweep incomplete", "error", err)
		}
	}})
	feedsService := &feeds.Service{Logger: sc.Logger, StagingDir: sc.Config.FeedStagingDir, DB: sc.DB, MultiMarket: true, Queries: queries, Objects: assetstore.FeedObjects(sc.ThemeObjects, sc.Config.AssetsDir)}
	jobs = append(jobs, schedule.Job{Name: feeds.Job, Every: time.Minute, Timeout: feeds.SweepTimeout, Run: func(ctx context.Context) {
		if err := feedsService.Run(ctx, stores); err != nil {
			sc.Logger.Error("product feed sweep failed", "error", err)
		}
	}})

	exit := &storeexit.Service{DB: sc.DB, Logger: sc.Logger}
	jobs = append(jobs, schedule.Job{Name: "store_exit", Every: time.Minute, Timeout: time.Minute, Run: exit.Sweep})
	// Owner archive requests (merchant-admin.md "Store exit archive"). One run may build a large
	// store: its timeout covers the build and upload leases, and a run cut short costs no attempt.
	if sc.Config.ExitObjects.Bucket != "" {
		archiver := &storeexit.Archiver{DB: sc.DB, Objects: sc.Config.ExitObjects, SealingKey: sc.SealingKey, Indexed: os.Getenv("EXIT_ARCHIVE_FORMAT") == "3", Reviews: sc.Config.ReviewObjects,
			Themes: storeexit.ThemeSource{Objects: sc.ThemeObjects, LegacyAssets: sc.Config.AssetsDir}, PrivateRoot: sc.Config.ExitStagingDir, Logger: sc.Logger}
		jobs = append(jobs, schedule.Job{Name: "store_exit_archives", Every: time.Minute, Timeout: 55 * time.Minute, Run: archiver.Run})
	}
	// Owners' erasure requests: rows first, then the wait for every private copy to be deleted.
	erasures := &dataretention.Erasures{DB: sc.DB, CustomDataUsage: customdata.ApplyUsage, Logger: sc.Logger}
	jobs = append(jobs, schedule.Job{Name: "privacy_erasures", Every: time.Minute, Timeout: 5 * time.Minute, Run: erasures.Run})
	// Audit rows expire after a year; rows from before audit summaries are rewritten (audit R8 K-06).
	retention := &auditretention.Service{DB: sc.DB, Logger: sc.Logger, Now: sc.Now}
	jobs = append(jobs, schedule.Job{Name: "audit_retention", Every: 6 * time.Hour, Timeout: 10 * time.Minute, Run: retention.Run})
	dataRetention := &dataretention.Service{DB: sc.DB, Logger: sc.Logger, Now: sc.Now}
	jobs = append(jobs, schedule.Job{Name: "data_retention", Every: 6 * time.Hour, Timeout: 10 * time.Minute, Run: dataRetention.Run})
	// Events the bus consumers quarantined are kept 30 days; each run reports what is held per consumer.
	quarantine := &eventquarantine.Pruner{DB: sc.DB, Logger: sc.Logger, Now: sc.Now}
	jobs = append(jobs, schedule.Job{Name: "event_quarantine_retention", Every: time.Hour, Timeout: time.Minute, Run: quarantine.Run})
	cleanup := &reviews.MediaCleanup{Worker: reviews.MediaWorker{DB: sc.DB, Publisher: reviews.MediaPublisher{Private: sc.Config.ReviewObjects}}, Logger: sc.Logger}
	jobs = append(jobs, schedule.Job{Name: "review_media_cleanup", Every: time.Minute, Timeout: time.Minute, Run: cleanup.Run})
	reviewService := &reviews.Service{DB: sc.DB, Key: sc.SealingKey, Sender: &email.Client{HTTP: sc.HTTP}, Now: sc.Now, Scheme: "https"}
	jobs = append(jobs, schedule.Job{Name: "review_invitations", Every: time.Hour, Timeout: 10 * time.Minute, Run: func(ctx context.Context) {
		stores.SweepLocal(ctx, "review_invitations", 2*time.Minute, reviewService.Run)
	}})
	sessionDelivery := &sessions.Service{DB: sc.DB, Now: sc.Now}
	jobs = append(jobs, schedule.Job{Name: "session_delivery", Every: 5 * time.Minute, Timeout: 4 * time.Minute, Run: func(ctx context.Context) {
		if err := sessionDelivery.Expire(ctx); err != nil {
			sc.Logger.Error("expiring session counts failed", "error", err)
		}

		stores.SweepLocal(ctx, "session_delivery", 2*time.Minute, sessionDelivery.RunPG)
	}})
	publication := &themepublish.Service{DB: sc.DB, Now: sc.Now}
	jobs = append(jobs, schedule.Job{Name: "theme_publication", Every: 15 * time.Second, Timeout: time.Minute, Run: func(ctx context.Context) {
		if err := publication.Run(ctx); err != nil {
			sc.Logger.Error("scheduled theme publication incomplete", "error", err)
		}
	}})
	gc := &themegc.Service{DB: sc.DB, AssetsDir: sc.Config.AssetsDir}
	if objects := assetstore.SnapshotObjects(sc.ThemeObjects, sc.Config.AssetsDir); objects != nil {
		gc.ContentObjects = objects
		gc.SnapshotsOnly = sc.ThemeObjects == nil
	}
	jobs = append(jobs, schedule.Job{Name: "theme_gc", Every: time.Minute, Timeout: 30 * time.Second, Close: gc.Close, Run: func(ctx context.Context) {
		if err := gc.Run(ctx); err != nil {
			sc.Logger.Error("theme cleanup incomplete", "error", err)
		}
	}})
	if delivery != nil {
		jobs = append(jobs, applicationEventsJob(sc, delivery))
	}
	jobs = append(jobs, platformJobs(sc)...)
	return schedule.New(sc.DB, sc.Logger), jobs, stores
}

// defaultMediaQuotaBytes is the API's default hosted media allowance (MEDIA_QUOTA_BYTES there and here).
const defaultMediaQuotaBytes = 50 << 30

// platformJobs are the tasks of the instance's own features: direct hosts, store enrollment, forms, App Data, the app
// platform, hosted media, review media, theme snapshots and market exchange rates.
func platformJobs(sc *svc.ServiceContext) []schedule.Job {
	var jobs []schedule.Job
	enroll := enrollment.Service{DB: sc.DB, Now: sc.Now}
	jobs = append(jobs, schedule.Job{Name: "store_enrollment", Every: 15 * time.Second, Timeout: time.Minute, Run: func(ctx context.Context) {
		if err := enroll.Run(ctx); err != nil {
			sc.Logger.Error("store enrollment incomplete", "error", err)
		}
	}})
	jobs = append(jobs, mediaJobs(sc)...)
	if sc.Config.ReviewObjects.Bucket != "" {
		quota := int64(defaultMediaQuotaBytes)
		if configured, err := platformconfig.Int("MEDIA_QUOTA_BYTES", defaultMediaQuotaBytes); err == nil && configured > 0 {
			quota = int64(configured)
		}
		validator := &reviews.MediaWorker{DB: sc.DB, Publisher: reviews.MediaPublisher{Private: sc.Config.ReviewObjects},
			Quota:   func(context.Context, uuid.UUID) (int64, error) { return quota, nil },
			TxLimit: func(context.Context, pgx.Tx, uuid.UUID) (int64, error) { return quota, nil },
		}
		jobs = append(jobs, schedule.Job{Name: "review_media_validate", Every: 5 * time.Second, Timeout: 2 * time.Minute,
			Run: func(ctx context.Context) { validator.ValidateDue(ctx, sc.Logger) }})
	}
	if snapshots := themeSnapshots(sc); snapshots != nil {
		jobs = append(jobs, schedule.Job{Name: "theme_snapshots", Every: 15 * time.Second, Timeout: 3 * time.Minute, Run: func(ctx context.Context) {
			if err := snapshots.Run(ctx); err != nil {
				sc.Logger.Error("theme snapshot sweep failed", "error", err)
			}
		}})
	}
	// markets-automation.md "On the platform": the FX sync writes the markets documents in Postgres; the
	// runtime sweep delivers what changed. No store is called.
	fx := &fxsync.Service{Provider: &fxrates.Client{HTTP: sc.HTTP}, DB: sc.DB, Logger: sc.Logger, Now: sc.Now}
	return append(jobs, schedule.Job{Name: "market_fx", Every: time.Hour, Timeout: 10 * time.Minute, Run: fx.Run})
}

// Register the sweep only when a local browser and private storage are available.
func themeSnapshots(sc *svc.ServiceContext) *themesnapshots.Service {
	binary := themecover.ChromePath(sc.Config.Environment)
	objects := assetstore.SnapshotObjects(sc.ThemeObjects, sc.Config.AssetsDir)
	if objects == nil || binary == "" {
		return nil
	}
	capturer := &themesnapshots.LocalChromeCapturer{Binary: binary, AssetsBaseURL: platformconfig.String("ASSETS_BASE_URL", "")}
	return &themesnapshots.Service{DB: sc.DB, Objects: objects, PreviewOrigin: platformconfig.String("PREVIEW_ORIGIN", ""), Now: sc.Now, Capturer: capturer}
}
