// Command convert-annotations-71 is for offline copies only.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"tabcommerce.io/db-migrator/internal/annotationcopy"
)

func main() {
	name := flag.String("database", "", "expected name of the isolated copy")
	store := flag.String("store-id", "", "expected store UUID")
	sum := flag.String("source-sum", "", "original migrations.sum shipped with the source")
	flag.Parse()
	if flag.NArg() != 0 || *name == "" || *store == "" || *sum == "" {
		flag.Usage()
		os.Exit(2)
	}
	dir := os.Getenv("MIGRATIONS_DIR")
	if dir == "" {
		dir = "../../db/migrations"
	}
	if err := annotationcopy.Convert(context.Background(), os.Getenv("MERQA_OFFLINE_DSN"), *name, *store, dir, *sum); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Converted offline copy to version 72. Verify its data and run migrate up before opening.")
}
