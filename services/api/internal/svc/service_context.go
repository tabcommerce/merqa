package svc

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/assetstore"
	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/observability"
	"tabcommerce.io/platform/sealedbox"
)

// ServiceContext holds once-per-process resources. Modules receive narrow Deps
// built from it, not the whole context.
type ServiceContext struct {
	CustomerHook        platformevents.CustomerHook
	ThemeObjects        *assetstore.ThemeObjects
	Config              Config
	Logger              *slog.Logger
	DB                  *pgxpool.Pool
	Now                 func() time.Time
	Assets              assetstore.Dir
	SealingKey          *sealedbox.PrivateKey
	StorefrontPublicKey sealedbox.PublicKey
	// StorefrontOrigin builds store hosts and storefront URLs.
	StorefrontOrigin stores.Origin
}

func NewServiceContext(ctx context.Context, config Config) (*ServiceContext, error) {
	objects, err := config.ThemeObjects.Open(config.AssetsDir, config.AssetsDir+".staging")
	if err != nil {
		return nil, err
	}
	if config.ObjectOverlays && objects == nil {
		return nil, fmt.Errorf("THEME_OBJECT_OVERLAYS requires a theme object backend")
	}
	logger := observability.NewLogger("api", config.LogLevel, nil)
	key, err := sealedbox.ParseKeyring(config.SealingKey, config.SealingKeyPrevious)
	if err != nil {
		return nil, fmt.Errorf("SEALING_KEY or SEALING_KEY_PREVIOUS: %w", err)
	}
	sealedbox.WriteVersioned(config.SealingWriteVersioned)
	storefrontKey, err := sealedbox.ParsePublicKey(config.StorefrontSealingPublicKey)
	if err != nil {
		return nil, fmt.Errorf("STOREFRONT_SEALING_PUBLIC_KEY: %w", err)
	}
	origin, err := stores.ParseOrigin(config.StorefrontOrigin)
	if err != nil {
		return nil, fmt.Errorf("STOREFRONT_ORIGIN: %w", err)
	}
	// A store must not claim the label of one of the platform's own hosts.
	origin = origin.Reserve(config.AssetsBaseURL, config.PreviewOrigin)
	pool, err := openPool(ctx, config.PostgresDSN)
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
		ThemeObjects:        objects,
		Config:              config,
		Logger:              logger,
		DB:                  pool,
		Now:                 func() time.Time { return time.Now().UTC() },
		Assets:              assetstore.Dir{Root: config.AssetsDir},
		SealingKey:          key,
		StorefrontPublicKey: storefrontKey,
		// One merchant host gets at most 16 Admin calls in flight (API1-07).
		StorefrontOrigin: origin,
	}, nil
}

func (s *ServiceContext) Close() {
	if s.DB != nil {
		s.DB.Close()
	}
}

// openPool sizes the pool and sets session timeouts explicitly (PLT-12).
func openPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := platformdb.PoolConfigFromEnv(dsn, os.Getenv, 5, 60*time.Second)
	if err != nil {
		return nil, err
	}
	return platformdb.OpenPool(ctx, cfg)
}

// KeyRoot is what derived keys come from (Config.KeyDerivationRoot): KEY_DERIVATION_ROOT when
// set, else the current sealing key; "" without either (some tests).
func (s *ServiceContext) KeyRoot() string {
	if s.Config.KeyDerivationRoot != "" {
		return s.Config.KeyDerivationRoot
	}
	if s.SealingKey != nil {
		return s.SealingKey.Encode()
	}
	return ""
}
