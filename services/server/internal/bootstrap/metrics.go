package bootstrap

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/enginemetrics"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/wake"
)

// Validate the full answer set, then bind a concrete IP without another lookup.
func metricsAddress(ctx context.Context, address string, lookup func(context.Context, string, string) ([]netip.Addr, error)) (netip.AddrPort, error) {
	host, rawPort, err := net.SplitHostPort(address)
	if err != nil || host == "" || host == "*" {
		return netip.AddrPort{}, errors.New("METRICS_ADDR requires a host and port")
	}
	port, err := strconv.ParseUint(rawPort, 10, 16)
	if err != nil || port == 0 {
		return netip.AddrPort{}, errors.New("METRICS_ADDR requires a port from 1 to 65535")
	}
	ip, err := netip.ParseAddr(host)
	ips := []netip.Addr{ip}
	if err != nil {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ips, err = lookup(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return netip.AddrPort{}, errors.New("METRICS_ADDR hostname lookup failed or returned no addresses")
		}
	}
	for _, ip := range ips {
		if ip.Zone() != "" || !(ip.IsLoopback() || ip.IsPrivate()) {
			return netip.AddrPort{}, errors.New("METRICS_ADDR requires only loopback or private IP addresses")
		}
	}
	return netip.AddrPortFrom(ips[0], uint16(port)), nil
}

func metricsHandler(token string, s *enginemetrics.Snapshot) (http.Handler, error) {
	if token == "" || strings.ContainsAny(token, " \r\n\t") {
		return nil, errors.New("METRICS_ADDR requires MERQA_HOST_EDGE_TOKEN")
	}
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		auth := r.Header.Values("Authorization")
		if len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), want) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		io.WriteString(w, s.Text(time.Now()))
	}), nil
}

// Start before acquireOrWait so the same listener spans standby and takeover.
func startMetrics(ctx context.Context, cfg *pgxpool.Config, logger *slog.Logger) (context.Context, func(), error) {
	address := os.Getenv("METRICS_ADDR")
	if address == "" {
		return ctx, func() {}, nil
	}
	s := new(enginemetrics.Snapshot)
	h, err := metricsHandler(os.Getenv("MERQA_HOST_EDGE_TOKEN"), s)
	if err != nil {
		return ctx, nil, err
	}
	ap, err := metricsAddress(ctx, address, net.DefaultResolver.LookupNetIP)
	if err != nil {
		return ctx, nil, err
	}
	ln, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(ap))
	if err != nil {
		return ctx, nil, err
	}
	cfg.BeforeConnect = func(_ context.Context, c *pgx.ConnConfig) error {
		c.Tracer = &wake.CommitTracer{OnSuccess: s.Success}
		return nil
	}
	cfg.AfterConnect = func(_ context.Context, c *pgx.Conn) error {
		s.Start(c.PgConn().ParameterStatus("server_version"), os.Getenv("ENGINE_IMAGE"))
		return nil
	}
	server := platformhttp.NewServer(ln.Addr().String(), h)
	logger.Info("internal metrics listening", "address", ln.Addr())
	go func() {
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("internal metrics stopped", "error", err)
		}
	}()
	return enginemetrics.WithSnapshot(ctx, s), func() { _ = server.Close() }, nil
}
