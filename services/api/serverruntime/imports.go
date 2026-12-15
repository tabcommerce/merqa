package serverruntime

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/api/internal/modules/imports"
	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/publichttp"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
)

func WooImportRunner(db *pgxpool.Pool, key *sealedbox.PrivateKey, private bool) func(context.Context, riverqueue.WooImportPage) error {
	deps := wooImportDeps(db, key, private)
	dsn := os.Getenv("WOO_IMPORT_POSTGRES_DSN")
	if dsn == "" {
		return imports.New(deps).RunPage
	}
	return func(ctx context.Context, page riverqueue.WooImportPage) error {
		cfg, err := platformdb.PoolConfigFromEnv(dsn, os.Getenv, 1, 30*time.Second)
		if err != nil {
			return errors.New("invalid Woo writer database configuration")
		}
		cfg.MaxConns = 1
		pool, err := platformdb.OpenPool(ctx, cfg)
		if err != nil {
			return errors.New("cannot open Woo writer database or verify its store identity")
		}
		defer pool.Close()
		pageDeps := deps
		pageDeps.DB = pool
		return imports.New(pageDeps).RunPage(ctx, page)
	}
}

func wooImportDeps(db *pgxpool.Pool, key *sealedbox.PrivateKey, private bool) imports.Deps {
	return imports.Deps{DB: db, Sealing: key, PrivateSources: private, SourceHTTP: publichttp.NewMerchantClientWith(publichttp.MerchantOptions{Timeout: 15 * time.Second, AllowPrivate: private, PerHost: 2})}
}

// AppWooImportRunner keeps native writes on the existing API pool when web and jobs are composed.
func AppWooImportRunner(app *bootstrap.App) riverqueue.WooImportRunner {
	run := imports.New(wooImportDeps(app.ServiceContext.DB, app.ServiceContext.SealingKey, app.ServiceContext.Config.Environment == "development")).RunPage
	return func(_ *pgxpool.Pool, _ *sealedbox.PrivateKey, _ bool) func(context.Context, riverqueue.WooImportPage) error {
		return run
	}
}
