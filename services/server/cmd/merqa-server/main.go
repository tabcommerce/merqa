package main

import (
	"context"
	"errors"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"tabcommerce.io/platform/fence"
	"tabcommerce.io/platform/observability"
	"tabcommerce.io/server/internal/bootstrap"
)

func main() {
	if err := releasePaths(); err != nil {
		panic(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger := observability.NewLogger("merqa-server", os.Getenv("LOG_LEVEL"), nil)
	var err error
	if len(os.Args) > 1 && os.Args[1] == "setup-cert" {
		err = issueSetupCertificate(ctx, os.Args[2:])
	} else if len(os.Args) > 1 && os.Args[1] == "store" {
		err = runStore(ctx, os.Args[2:])
	} else {
		err = bootstrap.Run(ctx, os.Args[1:], logger)
	}
	if err != nil {
		var lost *fence.LostError
		if errors.As(err, &lost) {
			// The supervisor reports the child’s lease together with its own process exit.
			if len(os.Args) < 2 || os.Args[1] != "payments" {
				logger.Error("runtime lease lost, exiting", "slot", lost.Slot, "epoch", lost.Epoch, "error", err)
			}
		} else {
			logger.Error("runtime stopped", "error", err)
		}
		os.Exit(exitCode(err))
	}
}

// Native archives can be unpacked anywhere. Leave the caller's working
// directory alone so relative backup and restore arguments still work.
func releasePaths() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	if _, err := os.Stat(filepath.Join(dir, "VERSION")); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	for key, path := range map[string]string{
		"ADMIN_DIST_DIR": "admin", "MIGRATIONS_DIR": "db/migrations", "SAMPLE_STORE_DIR": "sample-store",
	} {
		if os.Getenv(key) == "" {
			if err := os.Setenv(key, filepath.Join(dir, path)); err != nil {
				return err
			}
		}
	}
	return nativeUpgradeOrigin()
}

// The installer that initiated an upgrade starts the replacement binary
// with its own environment. Derive the one shop origin before any service
// reads those settings. Never expose the old Admin or preview listeners.
func nativeUpgradeOrigin() error {
	if os.Getenv("MERQA_PREVIEW_LISTEN_ADDR") == "" {
		return nil
	}
	shop := os.Getenv("MERQA_STOREFRONT_HOSTS")
	origin := "https://" + shop
	if shop == "localhost" && os.Getenv("PUBLIC_SCHEME") == "http" {
		_, port, err := net.SplitHostPort(os.Getenv("LISTEN_ADDR"))
		if err != nil {
			return err
		}
		origin = "http://" + net.JoinHostPort(shop, port)
	}
	for _, key := range []string{"ADMIN_ORIGIN", "CUSTOMER_CODE_API_ORIGIN", "PREVIEW_ORIGIN"} {
		if err := os.Setenv(key, origin); err != nil {
			return err
		}
	}
	return nil
}
