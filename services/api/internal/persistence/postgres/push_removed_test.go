package postgres_test

import (
	"context"
	"os"
	"regexp"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

// Retired push-channel tables must stay outside the standalone schema and role grants.
var pushTables = []string{
	"google_connections", "google_oauth_attempts", "merchant_data_sources", "merchant_sync", "merchant_offer_work",
	"merchant_offer_issues", "meta_oauth_attempts", "meta_connections", "meta_catalog_sync",
}

func TestPushChannelTablesDropped(t *testing.T) {
	db := pgtest.Pool(t)
	for _, table := range pushTables {
		var exists bool
		if err := db.QueryRow(context.Background(), `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists); err != nil || exists {
			t.Errorf("%s still exists (%v)", table, err)
		}
	}
	for _, role := range []string{"api", "jobs", "storefront"} {
		raw, err := os.ReadFile("../../../../../db/roles/" + role + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range pushTables {
			if regexp.MustCompile(`\b` + table + `\b`).Match(raw) {
				t.Errorf("db/roles/%s.sql still names %s", role, table)
			}
		}
	}
}
