// Package samplestore provisions the bundled examples through Admin services.
package samplestore

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/api/internal/modules/media"
	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/api/internal/modules/runtime"
	"tabcommerce.io/api/internal/modules/shipping"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	usage "tabcommerce.io/domain/customdata"
	"tabcommerce.io/platform/assetstore"
)

type document struct {
	Version                             int
	Products                            []product
	Definitions                         []customdata.CDFieldsCreateRequest `json:"metafield_definitions"`
	Filters                             []string
	Collections, Pages, Blogs, Articles []entry
	Menus                               []menu
	Home                                map[string]any
	Footer                              struct{ Description, Signup string }
	Alt                                 map[string]string
}
type product struct {
	products.ProductInput
	Images     []string
	Variations []variation
	Metafields map[string]json.RawMessage
}
type variation struct {
	products.NewVariation
	Image  string
	Weight *string
}
type entry struct {
	content.ContentInput
	Image, Blog string
	Products    []string
}
type menu struct {
	Title, Slug string
	Items       []struct {
		content.MenuItem
		Resource string
	}
}
type importer struct {
	bindRefs bool
	files    []string
	registry huma.Registry
	document
	actor  audit.Actor
	ids    map[string]int64
	images map[string]int64
	base   *themes.Service
	main   uuid.UUID
}

func Install(ctx context.Context, db *pgxpool.Pool, id uuid.UUID) error {
	q := sqlc.New(db)
	ok, err := q.CanInstallSamples(ctx)
	if err != nil || !ok.Bool {
		return err
	}
	return bundle(id, func(i *importer, root *os.Root) error { return i.install(ctx, db, root) })
}

// Check verifies every local reference when assembling the image, without a database.
func Check() error { return bundle(uuid.Nil, nil) }

func bundle(id uuid.UUID, apply func(*importer, *os.Root) error) error {
	dir := os.Getenv("SAMPLE_STORE_DIR")
	if dir == "" {
		dir = "sample-store"
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.Open("store.json")
	if err != nil {
		return err
	}
	defer f.Close()
	i := importer{actor: audit.Actor{StoreID: id}, ids: map[string]int64{}, images: map[string]int64{}}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err = dec.Decode(&i.document); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF || i.Version != 1 || len(i.Products) == 0 {
		return fmt.Errorf("invalid store.json")
	}
	if err := i.checkFiles(root); err != nil {
		return err
	}
	if apply == nil {
		return nil
	}
	return apply(&i, root)
}

func (i *importer) install(ctx context.Context, db *pgxpool.Pool, root *os.Root) error {
	id := i.actor.StoreID
	assets := assetDir()
	if err := i.prepare(ctx, db, root, assets); err != nil {
		return fmt.Errorf("prepare samples: %w", err)
	}
	edits, err := i.themeEdits()
	if err != nil {
		return err
	}
	var commit func(pgx.Tx) error
	if len(edits) > 0 {
		commit, err = i.base.PrepareLocal(ctx, id, i.main, edits)
		if err != nil {
			return fmt.Errorf("theme: %w", err)
		}
	}
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		ok, err := q.CanInstallSamples(ctx)
		if err != nil || !ok.Bool {
			return err
		}
		log := audit.New(audit.Deps{DB: tx, Logger: slog.Default()})
		if err = i.catalog(ctx, products.New(products.Deps{DB: tx, Audit: log}), customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: batch{tx}, Usage: usage.ApplyUsage, ProductFieldsChanged: content.ProductFieldsChanged}, Audit: log})); err != nil {
			return err
		}
		if err = i.content(ctx, content.New(content.Deps{DB: tx, Audit: log})); err != nil {
			return err
		}
		if commit != nil {
			i.bindRefs = true
			if err = commit(tx); err != nil {
				return fmt.Errorf("theme: %w", err)
			}
		}
		return q.FinishSampleInstall(ctx)
	})
}

// Stage local files before taking the catalog lock. Upload intents are stable
// across restarts. Base and shipping are created only when missing.
func (i *importer) prepare(ctx context.Context, db *pgxpool.Pool, root *os.Root, assets string) error {
	id := i.actor.StoreID
	row, err := sqlc.New(db).ReadSetup(ctx)
	if err != nil {
		return err
	}
	if row.Country == "" {
		country := "US"
		if _, err = stores.New(stores.Deps{DB: db}).ApplySetup(ctx, id, stores.SetupPatch{WizardSetupPatch: stores.WizardSetupPatch{Country: &country}}, true); err != nil {
			return err
		}
	}
	logger := slog.Default()
	log := audit.New(audit.Deps{DB: db, Logger: logger})
	ship := shipping.New(shipping.Deps{DB: db, Runtime: runtime.New(runtime.Deps{DB: db, Logger: logger}), Record: log.Record, Logger: logger})
	state, err := ship.Get(ctx, id)
	if err != nil {
		return err
	}
	if len(state.Options) == 0 {
		for _, m := range state.Markets {
			if m.Primary {
				enabled := true
				_, err = ship.Change(ctx, i.actor, shipping.ActionSaveOption, shipping.Mutation{Version: state.Version, Key: "initial_shipping_option", MarketID: m.ID, Enabled: &enabled, Title: "Standard shipping", Rates: []shipping.Rate{{ID: "standard", Type: "flat", Cost: "0"}}})
				if err != nil {
					return fmt.Errorf("shipping: %w", err)
				}
			}
		}
	}
	i.base = themes.New(themes.Deps{DB: db, Assets: assetstore.Dir{Root: assets}})
	main, err := i.base.EnsureSampleTheme(ctx, id, os.Getenv("SAMPLE_THEME_ZIP"))
	if err != nil {
		return err
	}
	i.main = main.ID
	lib := &media.Library{DB: db, Root: filepath.Join(assets, "media")}
	return i.upload(ctx, root, content.New(content.Deps{DB: db, Library: lib, Audit: log}))
}

// Custom data also opens read snapshots. Reads in the import must see prior writes.
type batch struct{ pgx.Tx }

func (b batch) BeginTx(ctx context.Context, _ pgx.TxOptions) (pgx.Tx, error) { return b.Begin(ctx) }

func assetDir() string {
	if path := os.Getenv("ASSETS_DIR"); path != "" {
		return path
	}
	return "assets"
}
func Base(ctx context.Context, db *pgxpool.Pool, id uuid.UUID) error {
	_, err := themes.New(themes.Deps{DB: db, Assets: assetstore.Dir{Root: assetDir()}}).EnsureStarter(ctx, id)
	return err
}
