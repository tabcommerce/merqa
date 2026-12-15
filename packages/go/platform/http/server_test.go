package platformhttp

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestServeStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	server := NewServer("127.0.0.1:0", http.NotFoundHandler())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, server, slog.New(slog.NewTextHandler(io.Discard, nil))) }()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v, want nil after cancel", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after context cancel")
	}
}

type rootKey struct{}

// A request that was running when the process was told to stop (a checkout that may already have
// charged the shopper) keeps the root context's values but is not cancelled with it: it finishes
// within the grace period.
func TestShutdownKeepsInFlightRequestsAlive(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), rootKey{}, "root"))
	started, release := make(chan struct{}), make(chan struct{})
	var seenErr error
	var seenValue any
	server := NewServer(addr, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		seenErr, seenValue = r.Context().Err(), r.Context().Value(rootKey{})
		w.WriteHeader(http.StatusNoContent)
	}))
	done := make(chan error, 1)
	go func() { done <- ServeGrace(ctx, server, slog.New(slog.NewTextHandler(io.Discard, nil)), 5*time.Second) }()
	answered := make(chan int, 1)
	go func() {
		for range 100 {
			res, err := http.Get("http://" + addr + "/")
			if err == nil {
				_ = res.Body.Close()
				answered <- res.StatusCode
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		answered <- 0
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the request never reached the handler")
	}
	cancel()
	time.Sleep(100 * time.Millisecond)
	close(release)
	if code := <-answered; code != http.StatusNoContent {
		t.Fatalf("the in-flight request must finish, got %d", code)
	}
	if seenErr != nil || seenValue != "root" {
		t.Fatalf("handler context: err %v, value %v", seenErr, seenValue)
	}
	if err := <-done; err != nil {
		t.Fatalf("graceful shutdown: %v", err)
	}
}
