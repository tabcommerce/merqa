package bootstrap

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"tabcommerce.io/platform/config"
)

func mainAddress() string {
	return config.String("LISTEN_ADDR", config.ListenAddress(config.String("PORT", "8080")))
}

type probeEndpoint struct {
	address string
	admin   bool
}

func runtimeEndpoints(role string) []probeEndpoint {
	adminAddr := os.Getenv("MERQA_ADMIN_LISTEN_ADDR")
	main := probeEndpoint{mainAddress(), role != "worker" && adminAddr == ""}
	if role != "worker" && adminAddr != "" {
		return []probeEndpoint{main, {adminAddr, true}}
	}
	return []probeEndpoint{main}
}

// healthcheck probes each listener. Without a flag it is the liveness check the image runs: a store that is
// up but cannot reach its database, or waits for another copy's lease, still passes, so a platform that
// restarts unhealthy containers leaves it be (a restart fixes neither, and would wait for the lease again).
// --ready also wants /readyz 200: the store can serve now. Compose reports it, and alerting watches it.
// --smoke is --ready plus a storefront request, for smoke.sh.
func healthcheck(ctx context.Context, args []string) error {
	smoke := len(args) == 1 && args[0] == "--smoke"
	ready := smoke || len(args) == 1 && args[0] == "--ready"
	if len(args) != 0 && !ready {
		return errors.New("expected healthcheck [--ready|--smoke]")
	}
	for i, ep := range runtimeEndpoints(config.String("MERQA_ROLE", "all")) {
		if err := probeListener(ctx, ep, ready, smoke, i == 0); err != nil {
			return err
		}
	}
	return nil
}

func probeListener(ctx context.Context, ep probeEndpoint, ready, smoke, main bool) error {
	host, port, err := net.SplitHostPort(ep.address)
	if err != nil {
		return err
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	base := "http://" + net.JoinHostPort(host, port)
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	if os.Getenv("MERQA_ACME_DIR") != "" {
		name := os.Getenv("MERQA_STOREFRONT_HOSTS")
		if !main {
			name = os.Getenv("MERQA_ADMIN_HOSTS")
		}
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: strings.Split(name, ",")[0]}
		base = "https://" + net.JoinHostPort(host, port)
	}
	if certFile := os.Getenv("MERQA_ADMIN_TLS_CERT_FILE"); ep.admin && certFile != "" {
		data, err := os.ReadFile(certFile)
		if err != nil {
			return err
		}
		leaf, _ := pem.Decode(data)
		if leaf == nil || leaf.Type != "CERTIFICATE" {
			return errors.New("invalid admin TLS certificate")
		}
		// The local probe pins the configured leaf; its DNS name can differ from the bind address.
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || !bytes.Equal(cs.PeerCertificates[0].Raw, leaf.Bytes) {
				return errors.New("unexpected admin TLS certificate")
			}
			return nil
		}}
		base = "https://" + net.JoinHostPort(host, port)
	}
	client := http.Client{Transport: transport, Timeout: 2500 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	check := func(path, host string, want int) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return err
		}
		if host != "" {
			req.Host = host
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if !ready && resp.StatusCode == 503 && resp.Header.Get(standbyHeader) == "1" {
			return nil
		}
		if resp.StatusCode != want {
			return fmt.Errorf("%s%s returned %d, expected %d", base, path, resp.StatusCode, want)
		}
		return nil
	}
	if err := check("/healthz", "", 204); err != nil {
		return err
	}
	if ready {
		if err := check("/readyz", "", 200); err != nil {
			return err
		}
	}
	if smoke {
		if main && config.String("MERQA_ROLE", "all") != "worker" {
			host, _, _ := strings.Cut(os.Getenv("MERQA_STOREFRONT_HOSTS"), ",")
			return check("/api/public/v1/products", strings.TrimSpace(host), 404)
		}
	}
	return nil
}
