package platformhttp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

const shutdownTimeout = 10 * time.Second

// NewServer returns an http.Server with the timeouts every service uses.
func NewServer(address string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              address,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// Serve listens on server.Addr and blocks until ctx is cancelled or the server
// fails, then shuts down gracefully.
func Serve(ctx context.Context, server *http.Server, logger *slog.Logger) error {
	return ServeGrace(ctx, server, logger, shutdownTimeout)
}

// ServeGrace is Serve with the time in-flight requests get to finish after ctx is cancelled. Requests
// see ctx's values but not its cancellation (unless server.BaseContext says otherwise): a request
// running when the process is told to stop, such as a checkout that may already have charged the
// shopper, runs to its own end instead of being cut off mid-call.
func ServeGrace(ctx context.Context, server *http.Server, logger *slog.Logger, grace time.Duration) error {
	if server.BaseContext == nil {
		base := context.WithoutCancel(ctx)
		server.BaseContext = func(net.Listener) context.Context { return base }
	}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", server.Addr, err)
	}
	logger.InfoContext(ctx, "http server listening", "address", listener.Addr().String())

	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	logger.InfoContext(ctx, "http server shutting down")
	return server.Shutdown(shutdownCtx)
}
