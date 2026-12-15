package main

import (
	"path/filepath"
	"testing"

	migrate "tabcommerce.io/db-migrator/serverruntime"
)

// The exit status tells a control plane which way to roll an upgrade back without reading the report.
func TestMigrateCheckDownExitCodes(t *testing.T) {
	dir, err := filepath.Abs("../../../../db/migrations")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MIGRATIONS_DIR", dir)
	for status, args := range map[int][]string{
		0:  {"check-down", "--from", "27", "1"},
		2:  {"check-down", "--from", "27"},
		12: {"check-down", "--from", "27", "--to", "24"},
		14: {"check-down", "--from", "999", "1"},
	} {
		if got := exitCode(migrate.Run(args)); got != status {
			t.Errorf("migrate %q exits %d, want %d", args, got, status)
		}
	}
}
