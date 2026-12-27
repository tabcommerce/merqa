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
	"tabcommerce.io/platform/membudget/exportgate"
	"tabcommerce.io/platform/schemaversion"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/platform/storeidentity"
)

func registerStoreArchive[C ~func(context.Context, []string) error](commands map[string]C) {
	commands["export"] = exportArchive
	commands["restore"] = restoreArchive
	commands["open"] = openArchive
}

func exportArchive(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("store export", flag.ContinueOnError)
	path := flags.String("out", "", "archive path")
	stdout := flags.Bool("stdout", false, "write ZIP to standard output")
	job := flags.String("job", "", "export job")
	shop := flags.String("slug", "", "shop label")
	if flags.Parse(args) != nil || flags.NArg() != 0 || (*path != "") == *stdout || (*stdout && *job == "") {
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
	if *job == "" {
		return storearchive.Export(ctx, db, id.String(), *path, *job, *shop, []byte(key.Encode()))
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(cache, "merqa", "store-export", id.String(), fmt.Sprintf("v%d-schema-%d", storearchive.FormatVersion, schemaversion.Head))
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	cached := filepath.Join(dir, fmt.Sprintf("%x.zip", sha256.Sum256([]byte(*job))))
	f, err := os.Open(cached)
	if errors.Is(err, os.ErrNotExist) {
		err = storearchive.Export(ctx, db, id.String(), cached, *job, *shop, []byte(key.Encode()))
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

func restoreArchive(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("store restore", flag.ContinueOnError)
	path := flags.String("in", "", "archive path")
	newID := flags.Bool("new-identity", false, "restore with the destination store identity")
	previousPayment := flags.String("previous-payments-sealing-key-file", "", "source payment sealing key file")
	previous := flags.String("previous-sealing-key-file", "", "source sealing key file")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *path == "" {
		return storeidentity.ErrArgument
	}
	target, err := sealedbox.ParsePrivateKey(os.Getenv("SEALING_KEY"))
	if err != nil {
		return errors.Join(storearchive.ErrCorrupt, err)
	}
	source := target
	if *previous != "" {
		raw, err := os.ReadFile(*previous)
		if err != nil {
			return err
		}
		defer clear(raw)
		source, err = sealedbox.ParsePrivateKey(strings.TrimSpace(string(raw)))
		if err != nil {
			return storearchive.ErrCorrupt
		}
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

// archiveOut receives the restore summary.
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
