package svc

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/jobs/internal/modules/schedule"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/observability"
	"tabcommerce.io/platform/publichttp"
	"tabcommerce.io/platform/sealedbox"
)

// ServiceContext holds once-per-process resources. Modules receive narrow Deps
// built from it, not the whole context.
type ServiceContext struct {
	ThemeObjects *assetstore.ThemeObjects
	Config       Config
	Logger       *slog.Logger
	DB           *pgxpool.Pool
	Now          func() time.Time
	// SealingKey opens the stored admin Bridge secrets.
	SealingKey *sealedbox.PrivateKey
	// HTTP calls merchant sites (Bridge, wp-cron.php) from the periodic sweeps, and the providers
	// stores share (email, billing, Cloudflare, Google).
	HTTP *http.Client
	// NotificationHTTP calls merchant sites from the notification queue (bounded per host).
	NotificationHTTP *http.Client
}

func NewServiceContext(ctx context.Context, config Config) (*ServiceContext, error) {
	objects, err := config.ThemeObjects.Open(config.AssetsDir, config.AssetsDir+".staging")
	if err != nil {
		return nil, err
	}
	logger := observability.NewLogger("jobs", config.LogLevel, nil)
	key, err := sealedbox.ParseKeyring(config.SealingKey, config.SealingKeyPrevious)
	if err != nil {
		return nil, fmt.Errorf("SEALING_KEY or SEALING_KEY_PREVIOUS: %w", err)
	}
	pool, err := platformdb.OpenPool(ctx, config.Postgres)
	if err != nil {
		return nil, err
	}
	if pool != nil {
		phase, err := sqlc.New(pool).ThemeStorageControl(ctx)
		if err != nil {
			pool.Close()
			return nil, fmt.Errorf("read theme storage phase: %w", err)
		}
		if err := config.ThemeObjects.CheckPhase(phase.Phase); err != nil {
			pool.Close()
			return nil, err
		}
	}
	return &ServiceContext{
		ThemeObjects: objects,
		Config:       config,
		Logger:       logger,
		DB:           pool,
		Now:          func() time.Time { return time.Now().UTC() },
		SealingKey:   key,
		HTTP:         publichttp.NewMerchantClient(60*time.Second, config.Environment == "development"),
		// ponytail: the sweeps stay unbounded per host; give them this bound too if a sweep ever
		// sends one store more than one request at a time.
		NotificationHTTP: NotificationHTTP(config.Environment == "development"),
	}, nil
}

// NotificationHTTP is the merchant client of the notification queue's Bridge calls. Every periodic
// sweep visits a store with one request at a time, but all NotificationWorkers can pick up one store's
// email jobs: one merchant host gets at most half of them in this process, and a job past that is
// refused at once (publichttp.ErrHostBusy) and retried by River with nothing sent. Only merchant hosts:
// a bound on a provider every store shares (Resend, Stripe, Cloudflare) would refuse healthy traffic.
func NotificationHTTP(development bool) *http.Client {
	return publichttp.NewMerchantClientWith(publichttp.MerchantOptions{Timeout: 60 * time.Second, AllowPrivate: development, PerHost: schedule.NotificationWorkers / 2})
}

func (s *ServiceContext) Close() {
	if s.DB != nil {
		s.DB.Close()
	}
}

// KeyRoot is what app event signing secrets come from: KEY_DERIVATION_ROOT when set, else the
// current sealing key; "" without either (some tests).
func (s *ServiceContext) KeyRoot() string {
	if s.Config.KeyDerivationRoot != "" {
		return s.Config.KeyDerivationRoot
	}
	if s.SealingKey != nil {
		return s.SealingKey.Encode()
	}
	return ""
}
