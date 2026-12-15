package bootstrap

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/schemaversion"
)

// Refusals of `migrate check-down` (db/README.md "Rolling a version back"). The report is printed
// in every case; the error names the worst finding of the range.
var (
	ErrCheckDownArgument = errors.New("usage: migrate check-down [--from <version>] (<steps> | --to <version>)")
	// ErrDownLosesData: every migration of the range has a down, and running them loses data.
	ErrDownLosesData = errors.New("down_loses_data: rolling back this range loses data")
	// ErrNoDown: a migration of the range cannot be rolled back at all.
	ErrNoDown = errors.New("no_down: a migration of this range has no down")
	// ErrUnknownMigration: the range holds a version this binary does not describe, as when the
	// database was migrated by a newer release. Ask that release.
	ErrUnknownMigration = errors.New("unknown_migration: this binary does not describe every migration of this range")
)

// Reversibility is what the author of a migration states about rolling it back. It is written by
// hand beside the migration (reversibility.json) and never derived from the SQL.
type Reversibility struct {
	// Down: the down file returns the schema the previous version runs on.
	Down bool `json:"down"`
	// DownLoses is the data written under this version that the down discards.
	DownLoses []string `json:"down_loses"`
	// UpLoses is the data the up removed and the down does not bring back.
	UpLoses []string `json:"up_loses"`
	Note    string   `json:"note"`
}

//go:embed reversibility.json
var reversibilityJSON []byte

func reversibility() (map[int]Reversibility, error) {
	raw := map[string]Reversibility{}
	decoder := json.NewDecoder(bytes.NewReader(reversibilityJSON))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return nil, err
	}
	out := make(map[int]Reversibility, len(raw))
	for key, entry := range raw {
		version, err := strconv.Atoi(key)
		if err != nil || version < 1 || strconv.Itoa(version) != key {
			return nil, fmt.Errorf("reversibility.json: version %q", key)
		}
		out[version] = entry
	}
	return out, nil
}

type checkedMigration struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	// Known is false for a version this binary has no statement or no files for.
	Known     bool     `json:"known"`
	Down      bool     `json:"down"`
	LosesData bool     `json:"loses_data"`
	DownLoses []string `json:"down_loses"`
	UpLoses   []string `json:"up_loses"`
	Note      string   `json:"note"`
}

type downReport struct {
	From int `json:"from"`
	To   int `json:"to"`
	// Verdict is lossless, down_loses_data, no_down or unknown_migration.
	Verdict    string             `json:"verdict"`
	Lossless   bool               `json:"lossless"`
	Migrations []checkedMigration `json:"migrations"`
}

var migrationFile = regexp.MustCompile(`^(\d{6})_([a-z0-9_]+)\.(up|down)\.sql$`)

// checkRange describes rolling the schema back from version from to version to, newest first: the
// order `migrate down` runs them in. names and downs come from the migration directory.
func checkRange(from, to int, stated map[int]Reversibility, names map[int]string, downs map[int]bool) (downReport, error) {
	report := downReport{From: from, To: to, Verdict: "lossless", Migrations: []checkedMigration{}}
	var worst error
	rank := map[error]int{nil: 0, ErrDownLosesData: 1, ErrNoDown: 2, ErrUnknownMigration: 3}
	for version := from; version > to; version-- {
		entry, known := stated[version]
		name, onDisk := names[version]
		item := checkedMigration{Version: version, Name: name, Known: known && onDisk, DownLoses: []string{}, UpLoses: []string{}}
		var found error
		switch {
		case !item.Known:
			found = ErrUnknownMigration
		case !entry.Down || !downs[version]:
			found = ErrNoDown
			item.Note = entry.Note
		default:
			item.Down, item.Note = true, entry.Note
			item.DownLoses, item.UpLoses = append(item.DownLoses, entry.DownLoses...), append(item.UpLoses, entry.UpLoses...)
			if item.LosesData = len(item.DownLoses)+len(item.UpLoses) > 0; item.LosesData {
				found = ErrDownLosesData
			}
		}
		if rank[found] > rank[worst] {
			worst = found
		}
		report.Migrations = append(report.Migrations, item)
	}
	switch worst {
	case ErrDownLosesData:
		report.Verdict = "down_loses_data"
	case ErrNoDown:
		report.Verdict = "no_down"
	case ErrUnknownMigration:
		report.Verdict = "unknown_migration"
	}
	report.Lossless = worst == nil
	return report, worst
}

// migrationFiles lists the name of every version in dir and whether its down file is there.
func migrationFiles(dir string) (names map[int]string, downs map[int]bool, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	names, downs = map[int]string{}, map[int]bool{}
	for _, entry := range entries {
		m := migrationFile.FindStringSubmatch(entry.Name())
		if m == nil {
			continue
		}
		version, _ := strconv.Atoi(m[1])
		if m[3] == "up" && !entry.IsDir() {
			names[version] = m[2]
			info, err := os.Stat(filepath.Join(dir, m[1]+"_"+m[2]+".down.sql"))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, nil, err
			}
			downs[version] = err == nil && info.Mode().IsRegular()
		}
	}
	return names, downs, nil
}

// appliedVersion reads the schema version without taking the migration lock or writing anything.
// A database no migration ran on is at version 0.
func appliedVersion(ctx context.Context, dsn string) (int, error) {
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	version, dirty, err := schemaversion.Applied(ctx, db)
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.As(err, &pg) && pg.Code == "42P01":
		return 0, nil
	case err != nil:
		return 0, err
	case dirty:
		return 0, fmt.Errorf("schema version %d is dirty: repair it before rolling back", version)
	}
	return version, nil
}

// checkDown is `migrate check-down`: what rolling the schema back would do, without doing it.
// The current version comes from --from or, without it, from the database; current reads it.
func checkDown(args []string, dir string, current func() (int, error), w io.Writer) error {
	flags := flag.NewFlagSet("migrate check-down", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	from := flags.Int("from", -1, "current schema version; read from the database when absent")
	to := flags.Int("to", -1, "target schema version")
	if flags.Parse(args) != nil || flags.NArg() > 1 || (flags.NArg() == 1) == (*to >= 0) {
		return ErrCheckDownArgument
	}
	given := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if given["from"] && *from < 0 || given["to"] && *to < 0 {
		return ErrCheckDownArgument
	}
	if !given["from"] {
		version, err := current()
		if err != nil {
			return err
		}
		*from = version
	}
	// Migration filenames reserve six decimal digits for the version.
	if *from < 0 || *from > 999999 {
		return ErrCheckDownArgument
	}
	if flags.NArg() == 1 {
		steps, err := strconv.Atoi(flags.Arg(0))
		if err != nil || steps < 1 {
			return ErrCheckDownArgument
		}
		*to = *from - steps
	}
	if *to < 0 || *to > *from {
		return fmt.Errorf("%w: cannot go from version %d down to %d", ErrCheckDownArgument, *from, *to)
	}
	stated, err := reversibility()
	if err != nil {
		return err
	}
	names, downs, err := migrationFiles(dir)
	if err != nil {
		return err
	}
	report, verdict := checkRange(*from, *to, stated, names, downs)
	if err := json.NewEncoder(w).Encode(report); err != nil {
		return err
	}
	return verdict
}
