package platformhttp

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestServeDebug(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := ServeDebug(context.Background(), "", logger); err != nil {
		t.Fatalf("an empty address is off, got %v", err)
	}
	for _, address := range []string{"0.0.0.0:6060", ":6060", "10.0.0.5:6060", "localhost:6060", "example.com:6060"} {
		if err := ServeDebug(context.Background(), address, logger); err == nil || !strings.Contains(err.Error(), "DEBUG_ADDR") {
			t.Fatalf("%s must be refused, got %v", address, err)
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeDebug(ctx, address, logger) }()
	var body string
	for i := 0; i < 100; i++ {
		res, err := http.Get("http://" + address + "/debug/pprof/")
		if err == nil {
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			body = string(b)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(body, "goroutine") {
		t.Fatalf("profiler index not served: %q", body)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}
