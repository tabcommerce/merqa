package platformhttp

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
)

// ServeDebug serves Go's profiler (/debug/pprof/) on address until ctx is cancelled. An empty
// address means off, which is the default everywhere. Profiles show memory contents, so only a
// loopback address is accepted: an operator reaches it from the host itself (or through SSH).
//
//	DEBUG_ADDR=127.0.0.1:6061   go tool pprof http://127.0.0.1:6061/debug/pprof/profile?seconds=20
func ServeDebug(ctx context.Context, address string, logger *slog.Logger) error {
	if address == "" {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("DEBUG_ADDR: %w", err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("DEBUG_ADDR must be a loopback IP address, got %q", host)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	server := NewServer(address, mux)
	// A CPU profile or trace streams for as long as the operator asked.
	server.WriteTimeout = 0
	return Serve(ctx, server, logger)
}
