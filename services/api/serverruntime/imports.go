package serverruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/api/internal/modules/imports"
	"tabcommerce.io/api/internal/modules/media"
	"tabcommerce.io/platform/assetstore"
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
		pageDeps := wooImportDeps(pool, key, private)
		return imports.New(pageDeps).RunPage(ctx, page)
	}
}

func wooImportDeps(db *pgxpool.Pool, key *sealedbox.PrivateKey, private bool) imports.Deps {
	deps := imports.Deps{DB: db, Sealing: key, PrivateSources: private, SourceHTTP: publichttp.NewMerchantClientWith(publichttp.MerchantOptions{Timeout: 15 * time.Second, AllowPrivate: private, PerHost: 2})}
	if root := os.Getenv("ASSETS_DIR"); root != "" {
		library := &media.Library{DB: db, Key: key, Root: filepath.Join(root, "media"), PublicBase: os.Getenv("MEDIA_PUBLIC_BASE")}
		if objects := assetstore.PublicMediaFromEnv(); objects.Bucket != "" {
			library.Objects = &objects
		}
		deps.ImportMedia = library.Import
	}
	return deps
}

// AppWooImportRunner keeps native writes on the existing API pool when web and jobs are composed.
func AppWooImportRunner(app *bootstrap.App) riverqueue.WooImportRunner {
	sc := app.ServiceContext
	deps := wooImportDeps(sc.DB, sc.SealingKey, sc.Config.Environment == "development")
	library := &media.Library{DB: sc.DB, Key: sc.SealingKey, Root: filepath.Join(sc.Config.AssetsDir, "media"), PublicBase: sc.Config.Media.PublicBase}
	if objects := sc.Config.Media.PublicObjects; objects.Bucket != "" {
		objects.Now = sc.Now
		library.Objects = &objects
	}
	deps.ImportMedia = library.Import
	run := imports.New(deps).RunPage
	return func(_ *pgxpool.Pool, _ *sealedbox.PrivateKey, _ bool) func(context.Context, riverqueue.WooImportPage) error {
		return run
	}
}
