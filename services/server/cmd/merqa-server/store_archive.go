package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	api "tabcommerce.io/api/serverruntime"
	"tabcommerce.io/jobs/storearchive"
	"tabcommerce.io/platform/exportzip"
	"tabcommerce.io/platform/membudget/exportgate"
	"tabcommerce.io/platform/schemaversion"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/platform/storeidentity"
)

func registerStoreArchive[C ~func(context.Context, []string) error](commands map[string]C) {
	commands["export"] = exportArchive
	commands["restore"] = restoreArchive
	commands["restore-portable"] = restorePortable
	commands["verify"] = verifyArchive
	commands["open"] = openArchive
}

func moveFlag(flags *flag.FlagSet) *string {
	var challenge string
	flags.Func("move-challenge", "SHA-256 for a closed native move", func(value string) error {
		if challenge != "" || !exportzip.ValidDigest(value) {
			return storeidentity.ErrArgument
		}
		challenge = value
		return nil
	})
	return &challenge
}

func exportArchive(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("store export", flag.ContinueOnError)
	challenge := moveFlag(flags)
	path := flags.String("out", "", "archive path")
	check := flags.Bool("check", false, "measure and verify a disposable read-only export")
	auto := flags.Bool("auto-format", false, "check version 3 if version 2 exceeds its manifest limit")
	format := flags.Int("format", storearchive.FormatVersion, "archive format (2 or 3)")
	stdout := flags.Bool("stdout", false, "write ZIP to standard output")
	job := flags.String("job", "", "export job")
	shop := flags.String("slug", "", "shop label")
	if flags.Parse(args) != nil || flags.NArg() != 0 || (*format != storearchive.FormatVersion && *format != exportzip.IndexedVersion) {
		return storeidentity.ErrArgument
	}
	if *auto {
		explicit := false
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "format" {
				explicit = true
			}
		})
		if !*check || explicit {
			return storeidentity.ErrArgument
		}
	}
	if *challenge != "" {
		if *check || *job != "" || *path == "" {
			return storeidentity.ErrArgument
		}
		ctx = storearchive.WithMoveChallenge(ctx, *challenge)
	}
	if *check {
		if *path != "" || *stdout || *job != "" {
			return storeidentity.ErrArgument
		}
	} else if (*path != "") == *stdout || (*stdout && *job == "") {
		return storeidentity.ErrArgument
	}
	key, err := sealedbox.ParsePrivateKey(os.Getenv("SEALING_KEY"))
	if err != nil {
		return err
	}
	release, err := exportgate.Export(ctx, os.Getenv("MERQA_LEASE_DIR"))
	if err != nil {
		return err
	}
	defer release()
	db, err := maintenancePool(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := schemaversion.Check(ctx, db); err != nil {
		return err
	}
	id, err := storeidentity.Load(ctx, db, os.Getenv("MERQA_STORE_ID"))
	if err != nil {
		return err
	}
	if *check {
		var report storearchive.Verification
		if *auto {
			report, err = storearchive.CheckUpgradeExport(ctx, db, id.String(), *shop, []byte(key.Encode()))
		} else {
			report, err = storearchive.CheckExport(ctx, db, id.String(), *shop, []byte(key.Encode()), *format)
		}
		if err != nil {
			return err
		}
		return json.NewEncoder(archiveOut).Encode(report)
	}
	if *job == "" {
		return storearchive.ExportVersion(ctx, db, id.String(), *path, *job, *shop, []byte(key.Encode()), *format)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(cache, "merqa", "store-export", id.String(), fmt.Sprintf("v%d-schema-%d", *format, schemaversion.Head))
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	cached := filepath.Join(dir, fmt.Sprintf("%x.zip", sha256.Sum256([]byte(*job))))
	f, err := os.Open(cached)
	if errors.Is(err, os.ErrNotExist) {
		err = storearchive.ExportVersion(ctx, db, id.String(), cached, *job, *shop, []byte(key.Encode()), *format)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		f, err = os.Open(cached)
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if *stdout {
		_, err = io.Copy(os.Stdout, f)
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(*path), ".store-export-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, f)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Link(tmp.Name(), *path)
}

// verifyArchive has no database dependency. Operators can authenticate a
// received ZIP without opening a target or loading source credentials into it.
func verifyArchive(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("store verify", flag.ContinueOnError)
	path := flags.String("in", "", "archive path")
	format := flags.Int("format", 0, "expected archive format")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *path == "" || *format < 0 || *format > exportzip.IndexedVersion {
		return storeidentity.ErrArgument
	}
	key, err := sealedbox.ParsePrivateKey(os.Getenv("SEALING_KEY"))
	if err != nil {
		return storearchive.ErrCorrupt
	}
	release, err := exportgate.Export(ctx, os.Getenv("MERQA_LEASE_DIR"))
	if err != nil {
		return err
	}
	defer release()
	report, err := storearchive.VerifyFile(*path, os.Getenv("MERQA_STORE_ID"), []byte(key.Encode()), *format)
	if err != nil {
		return err
	}
	return json.NewEncoder(archiveOut).Encode(report)
}

func restoreKeys(previous string) (*sealedbox.PrivateKey, *sealedbox.PrivateKey, error) {
	target, err := sealedbox.ParsePrivateKey(os.Getenv("SEALING_KEY"))
	if err != nil {
		return nil, nil, errors.Join(storearchive.ErrCorrupt, err)
	}
	if previous == "" {
		return target, target, nil
	}
	raw, err := os.ReadFile(previous)
	if err != nil {
		return nil, nil, err
	}
	defer clear(raw)
	source, err := sealedbox.ParsePrivateKey(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, nil, storearchive.ErrCorrupt
	}
	return source, target, nil
}

func restorePortable(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("store restore-portable", flag.ContinueOnError)
	dir := flags.String("in", "", "directory containing the flat owner download")
	receipt := flags.String("manifest-sha256", "", "trusted digest from the authenticated owner response")
	previous := flags.String("previous-sealing-key-file", "", "source sealing key file")
	expected := os.Getenv("MERQA_STORE_ID")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *dir == "" || expected == "" || !exportzip.ValidDigest(*receipt) {
		return storeidentity.ErrArgument
	}
	source, target, err := restoreKeys(*previous)
	if err != nil {
		return err
	}
	db, err := maintenancePool(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	if err = schemaversion.Check(ctx, db); err != nil {
		return err
	}
	if err = storearchive.RestorePortable(ctx, db, expected, *dir, *receipt, source, target); err != nil {
		return err
	}
	report, err := storearchive.Summary(ctx, db)
	if err != nil {
		return err
	}
	return json.NewEncoder(archiveOut).Encode(report)
}

func restoreArchive(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("store restore", flag.ContinueOnError)
	challenge := moveFlag(flags)
	path := flags.String("in", "", "archive path")
	newID := flags.Bool("new-identity", false, "restore with the destination store identity")
	previousPayment := flags.String("previous-payments-sealing-key-file", "", "source payment sealing key file")
	previous := flags.String("previous-sealing-key-file", "", "source sealing key file")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *path == "" {
		return storeidentity.ErrArgument
	}
	if *challenge != "" {
		if *newID {
			return storeidentity.ErrArgument
		}
		ctx = storearchive.WithMoveChallenge(ctx, *challenge)
	}
	source, target, err := restoreKeys(*previous)
	if err != nil {
		return err
	}
	var paymentSource, paymentTarget *sealedbox.PrivateKey
	if raw := os.Getenv("PAYMENTS_SEALING_KEY"); raw != "" {
		paymentTarget, err = sealedbox.ParsePrivateKey(raw)
		if err != nil {
			return storearchive.ErrCorrupt
		}
		paymentSource = paymentTarget
	}
	if *previousPayment != "" {
		raw, err := os.ReadFile(*previousPayment)
		if err != nil {
			return err
		}
		defer clear(raw)
		paymentSource, err = sealedbox.ParsePrivateKey(strings.TrimSpace(string(raw)))
		if err != nil || paymentTarget == nil {
			return storearchive.ErrCorrupt
		}
	}
	db, err := maintenancePool(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := schemaversion.Check(ctx, db); err != nil {
		return err
	}
	if err := storearchive.Restore(ctx, db, os.Getenv("MERQA_STORE_ID"), *path, source, target, paymentSource, paymentTarget, *newID); err != nil {
		return err
	}
	// The operator sees what the restore recorded, pending mail and webhooks it discarded included.
	summary, err := storearchive.Summary(ctx, db)
	if err != nil {
		return err
	}
	return json.NewEncoder(archiveOut).Encode(summary)
}

// archiveOut receives verification and restore summaries.
var archiveOut io.Writer = os.Stdout

func openArchive(ctx context.Context, args []string) error {
	if len(args) != 0 {
		return storeidentity.ErrArgument
	}
	db, err := maintenancePool(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	if err = schemaversion.Check(ctx, db); err != nil {
		return err
	}
	id, err := storeidentity.Load(ctx, db, os.Getenv("MERQA_STORE_ID"))
	if err != nil {
		return err
	}
	if err = api.ProbePaymentRole(ctx, os.Getenv("PAYMENTS_POSTGRES_DSN"), os.Getenv("PAYMENTS_DB_ROLE"), id.String()); err != nil {
		return err
	}
	return storearchive.Open(ctx, db, os.Getenv("MERQA_STORE_ID"), os.Getenv("MERQA_HOST_PURGE_URL") != "")
}

func archiveStatus(err error) int {
	switch {
	case errors.Is(err, storearchive.ErrNonempty):
		return 4
	case errors.Is(err, storearchive.ErrCorrupt):
		return 5
	}
	return 0
}
