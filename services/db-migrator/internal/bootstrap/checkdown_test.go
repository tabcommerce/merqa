package bootstrap

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/schemaversion"
)

func repoMigrations(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs("../../../../db/migrations")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// Every migration states its reversibility, and a stated down has its file: a migration added
// without a statement fails here, not on the day somebody needs to roll it back.
func TestEveryMigrationStatesItsReversibility(t *testing.T) {
	stated, err := reversibility()
	if err != nil {
		t.Fatal(err)
	}
	names, downs, err := migrationFiles(repoMigrations(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != schemaversion.Head {
		t.Fatalf("%d migrations on disk, head %d", len(names), schemaversion.Head)
	}
	for version := range names {
		entry, ok := stated[version]
		if !ok {
			t.Errorf("migration %d has no entry in reversibility.json", version)
		}
		if entry.Down && !downs[version] {
			t.Errorf("migration %d states a down and has no down file", version)
		}
		for _, text := range append(append([]string{}, entry.DownLoses...), entry.UpLoses...) {
			if strings.TrimSpace(text) == "" {
				t.Errorf("migration %d names an empty loss", version)
			}
		}
	}
	for version := range stated {
		if _, ok := names[version]; !ok {
			t.Errorf("reversibility.json describes migration %d, which does not exist", version)
		}
	}
}

func TestDataRewritesRequireRestore(t *testing.T) {
	for _, v := range []int{9, 14, 18, 20, 22, 23, 24} {
		err := checkDown([]string{"--from", strconv.Itoa(v), "1"}, repoMigrations(t), nil, io.Discard)
		if !errors.Is(err, ErrDownLosesData) {
			t.Errorf("migration %d: %v", v, err)
		}
	}
}

func TestCheckDownVerdicts(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"000001_a.up.sql", "000001_a.down.sql", "000002_b.up.sql", "000002_b.down.sql", "000003_c.up.sql",
		"000003_c.down.sql", "000004_d.up.sql", "000004_unrelated.down.sql", "000007_orphan.down.sql", "000005_e.up.sql", "000005_e.down.sql", "000006_f.up.sql", "000006_f.down.sql"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("SELECT 1;"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	names, downs, err := migrationFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	stated := map[int]Reversibility{
		1: {Down: true}, 2: {Down: true, DownLoses: []string{"t.c"}}, 3: {Down: true, Note: "kept"},
		4: {Down: true}, // stated, and its file is missing
		5: {Down: false}, 6: {Down: true, UpLoses: []string{"t"}},
		// 7 is on neither side: a newer release migrated this database.
	}
	cases := []struct {
		from, to int
		verdict  string
		want     error
	}{
		{1, 0, "lossless", nil},
		{3, 2, "lossless", nil},
		{3, 3, "lossless", nil},
		{3, 0, "down_loses_data", ErrDownLosesData},
		{6, 5, "down_loses_data", ErrDownLosesData},
		{4, 3, "no_down", ErrNoDown},
		{5, 4, "no_down", ErrNoDown},
		{6, 1, "no_down", ErrNoDown},
		{7, 0, "unknown_migration", ErrUnknownMigration},
	}
	for _, c := range cases {
		report, err := checkRange(c.from, c.to, stated, names, downs)
		if err != c.want || report.Verdict != c.verdict || report.Lossless != (c.want == nil) || len(report.Migrations) != c.from-c.to {
			t.Errorf("%d→%d: %+v, %v", c.from, c.to, report, err)
		}
	}
	report, _ := checkRange(3, 1, stated, names, downs)
	if first, second := report.Migrations[0], report.Migrations[1]; first.Version != 3 || first.Name != "c" || first.LosesData || first.Note != "kept" ||
		second.Version != 2 || !second.LosesData || !second.Down || second.DownLoses[0] != "t.c" {
		t.Fatalf("report: %+v", report)
	}
}

func TestCheckDownCommand(t *testing.T) {
	dir := repoMigrations(t)
	noDB := func() (int, error) { return 0, errors.New("the database was asked") }
	run := func(current func() (int, error), args ...string) (downReport, error) {
		t.Helper()
		var out bytes.Buffer
		err := checkDown(args, dir, current, &out)
		var report downReport
		if out.Len() > 0 {
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatalf("output %q: %v", out.String(), err)
			}
		}
		return report, err
	}
	for _, args := range [][]string{{}, {"x"}, {"0"}, {"1", "2"}, {"--to", "3", "1"}, {"--from", "2", "--to", "3"}, {"--from", "2", "3"}, {"--from", "-1", "1"}, {"--nope"}, {"--from", "1000000", "--to", "0"}} {
		if report, err := run(func() (int, error) { return 27, nil }, args...); !errors.Is(err, ErrCheckDownArgument) || report.Migrations != nil {
			t.Errorf("check-down %q: %+v, %v", args, report, err)
		}
	}
	// --from needs no database. 27 adds a trigger; 26 dropped a table; 25 added two.
	if report, err := run(noDB, "--from", "27", "1"); err != nil || !report.Lossless || report.To != 26 || report.Migrations[0].Name != "primary_domain_guard" {
		t.Fatalf("27→26: %+v, %v", report, err)
	}
	report, err := run(noDB, "--from", "27", "--to", "24")
	if !errors.Is(err, ErrDownLosesData) || report.Verdict != "down_loses_data" || len(report.Migrations) != 3 ||
		len(report.Migrations[1].UpLoses) != 1 || len(report.Migrations[2].DownLoses) != 2 {
		t.Fatalf("27→24: %+v, %v", report, err)
	}
	if report, err := run(noDB, "--from", "999", "1"); !errors.Is(err, ErrUnknownMigration) || report.Migrations[0].Known {
		t.Fatalf("a newer database: %+v, %v", report, err)
	}

	// Without --from the version is the database's, read without changing it.
	db := pgtest.IsolatedPool(t)
	current := func() (int, error) { return appliedVersion(t.Context(), db.Config().ConnString()) }
	// Version 40 cannot restore the required ZIP reference for database-only releases.
	if report, err := run(current, "--to", "26"); !errors.Is(err, ErrNoDown) || report.From != schemaversion.Head || report.Lossless {
		t.Fatalf("from the database: %+v, %v", report, err)
	}
	var version int
	var dirty bool
	if err := db.QueryRow(t.Context(), "SELECT version, dirty FROM schema_migrations").Scan(&version, &dirty); err != nil || version != schemaversion.Head || dirty {
		t.Fatalf("schema version after the check: %d dirty=%t, %v", version, dirty, err)
	}
	if _, err := db.Exec(t.Context(), "UPDATE schema_migrations SET dirty=true"); err != nil {
		t.Fatal(err)
	}
	if report, err := run(current, "1"); err == nil || errors.Is(err, ErrCheckDownArgument) || report.Migrations != nil {
		t.Fatalf("dirty version: %+v, %v", report, err)
	}
}

// A database no migration ran on is at version 0: there is nothing to roll back.
func TestCheckDownOnAnUnmigratedDatabase(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	if _, err := db.Exec(t.Context(), "DROP TABLE schema_migrations"); err != nil {
		t.Fatal(err)
	}
	if version, err := appliedVersion(t.Context(), db.Config().ConnString()); err != nil || version != 0 {
		t.Fatalf("version %d, %v", version, err)
	}
}
