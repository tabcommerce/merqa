// feed-reconcile registers one bounded page of unreferenced private feed objects for normal GC.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"tabcommerce.io/jobs/internal/modules/feeds"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/config"
	platformdb "tabcommerce.io/platform/db"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	after := flag.String("after", "", "resume after the previous result's next key")
	limit := flag.Int("limit", 64, "maximum keys per invocation (1-100)")
	flag.Parse()
	if *limit < 1 || *limit > 100 || flag.NArg() != 0 {
		return errors.New("expected -limit 1..100 and optional -after key")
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pool, err := platformdb.OpenPool(ctx, platformdb.PoolConfig{DSN: dsn})
	if err != nil {
		return errors.New("could not open Jobs database")
	}
	defer pool.Close()
	service := feeds.Service{Queries: sqlc.New(pool), Objects: objects}
	result, err := service.Inventory(ctx, *after, *limit)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
