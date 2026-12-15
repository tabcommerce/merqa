// theme-storage audits, backfills and verifies legacy theme content.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"tabcommerce.io/jobs/internal/modules/themestorage"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/config"
	platformdb "tabcommerce.io/platform/db"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	mode := flag.String("mode", "audit", "audit, backfill, reconcile, status, freeze, promote, resume, or restore-legacy")
	start := flag.String("after", "", "resume after the last reported SHA-256")
	limit := flag.Int("batch", 4, "maximum distinct hashes per batch (1-16)")
	epoch := flag.Int64("epoch", 0, "expected frozen epoch for promote or resume")
	delay := flag.Duration("delay", 250*time.Millisecond, "pause between batches")
	flag.Parse()
	cursor, err := hex.DecodeString(*start)
	if err != nil || (len(cursor) != 0 && len(cursor) != 32) || *limit < 1 || *limit > themestorage.MaxBatch || *delay < 0 {
		return errors.New("invalid cursor, batch size or delay")
	}
	if err := config.LoadDotEnv(); err != nil {
		return errors.New("could not read configuration")
	}
	root := os.Getenv("ASSETS_DIR")
	objects, err := assetstore.ThemeObjectConfigFromEnv().Open(root, root+".staging")
	if err != nil {
		return err
	}
	dsn, err := config.Required("POSTGRES_DSN")
	if err != nil {
		return err
	}
	pool, err := platformdb.OpenPool(ctx, platformdb.PoolConfig{DSN: dsn})
	if err != nil {
		return errors.New("could not open configured PostgreSQL database")
	}
	defer pool.Close()
	migration := themestorage.Migration{DB: pool, Objects: objects, AssetsDir: root}
	write := json.NewEncoder(os.Stdout)
	switch *mode {
	case "status", "freeze", "resume", "promote", "restore-legacy":
		var state themestorage.State
		switch *mode {
		case "status":
			state, err = migration.State(ctx)
		case "freeze":
			state, err = migration.Freeze(ctx)
		case "resume":
			state, err = migration.Resume(ctx, *epoch)
		case "promote":
			state, err = migration.Promote(ctx, *epoch, *limit)
		case "restore-legacy":
			state, err = migration.RestoreLegacy(ctx, *epoch, *limit)
		}
		if err != nil {
			return fmt.Errorf("theme storage %s: %w", *mode, err)
		}
		return write.Encode(state)
	}
	unresolved := 0
	for {
		batch, err := migration.Step(ctx, themestorage.Mode(*mode), cursor, *limit)
		if err != nil {
			return errors.New("theme storage pass interrupted; resume from the last printed cursor")
		}
		for _, issue := range batch.Issues {
			if err := write.Encode(map[string]string{"sha256": hex.EncodeToString(issue.SHA256[:]), "reason": issue.Reason}); err != nil {
				return err
			}
		}
		unresolved += len(batch.Issues)
		if err := write.Encode(map[string]any{
			"after": hex.EncodeToString(batch.After), "mode": *mode, "done": batch.Done,
			"scanned": batch.Scanned, "verified": batch.Verified, "bytes": batch.Bytes, "unresolved": unresolved,
		}); err != nil {
			return err
		}
		if batch.Done {
			if unresolved > 0 {
				return errors.New("theme storage pass found unresolved content; start a new reconcile after repair")
			}
			if *mode == string(themestorage.Reconcile) {
				count, err := migration.ReconcilePrivateReferences(ctx, *limit)
				if err != nil {
					return err
				}
				return write.Encode(map[string]int{"verified_package_and_preview_generations": count})
			}
			return nil
		}
		cursor = batch.After
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(*delay):
		}
	}
}
