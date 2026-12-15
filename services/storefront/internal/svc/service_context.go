package svc

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"github.com/google/uuid"
	"log/slog"
	"os"
	"tabcommerce.io/domain/platformevents"
	"time"

	ledger "tabcommerce.io/domain/payments"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/assetstore"
	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/observability"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/modules/lastgood"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// BuildID is set by the release build; it contains no environment secrets.
var BuildID = "development"

// ServiceContext holds once-per-process resources (architecture §2, §3).
type Marketing struct {
	CustomerHook       platformevents.CustomerHook
	ConfirmationSender func(context.Context, uuid.UUID, string, string, string, string) error
}

type ServiceContext struct {
	Marketing        Marketing
	CheckoutPayments *ledger.CheckoutClient
	ThemeObjects     *assetstore.ThemeObjects
	Config           Config
	Logger           *slog.Logger
	DB               *pgxpool.Pool
	Now              func() time.Time
	SealingKey       *sealedbox.PrivateKey
	// Outage is shared by every per-request read of DB that answers from its
	// last known value while PostgreSQL cannot be reached (package lastgood).
	Outage *lastgood.Outage
}

func NewServiceContext(ctx context.Context, config Config) (*ServiceContext, error) {
	var payments *ledger.CheckoutClient
	if config.CheckoutSigningSeed != "" {
		seed, err := base64.StdEncoding.Strict().DecodeString(config.CheckoutSigningSeed)
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, fmt.Errorf("invalid STOREFRONT_PAYMENTS_SIGNING_SEED")
		}
		payments, err = ledger.NewCheckoutClient(config.CheckoutPaymentsAddress, ed25519.NewKeyFromSeed(seed))
		if err != nil {
			return nil, fmt.Errorf("invalid checkout payments loopback address")
		}
	}
	objects, err := config.ThemeObjects.Open(config.AssetsDir)
	if err != nil {
		return nil, err
	}
	key, err := sealedbox.ParseKeyring(config.SealingKey, config.SealingKeyPrevious)
	if err != nil {
		return nil, fmt.Errorf("SEALING_KEY or SEALING_KEY_PREVIOUS: %w", err)
	}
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
	logger := observability.NewLogger("storefront", config.LogLevel, nil)
	return &ServiceContext{
		CheckoutPayments: payments,
		ThemeObjects:     objects,
		Config:           config,
		Logger:           logger,
		Outage:           &lastgood.Outage{Logger: logger},
		DB:               pool,
		Now:              func() time.Time { return time.Now().UTC() },
		SealingKey:       key,
	}, nil
}

func (s *ServiceContext) Close() {
	if s.DB != nil {
		s.DB.Close()
	}
}

// openPool sizes the pool and sets session timeouts explicitly (PLT-12).
func openPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := platformdb.PoolConfigFromEnv(dsn, os.Getenv, 5, 15*time.Second)
	if err != nil {
		return nil, err
	}
	return platformdb.OpenPool(ctx, cfg)
}
