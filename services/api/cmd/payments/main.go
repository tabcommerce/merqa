// Command payments runs the independent Commerce v2 payment process.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/platform/observability"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger := observability.NewLogger("payments", os.Getenv("LOG_LEVEL"), nil)
	if err := bootstrap.RunPayments(ctx, logger); err != nil {
		logger.Error("payments stopped", "error", err)
		os.Exit(1)
	}
}
