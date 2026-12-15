// Command external-app-stub runs the sample external app (docs/api/external-apps.md).
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"tabcommerce.io/server/internal/testing/externalappstub"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "external-app-stub:", err)
		os.Exit(1)
	}
}

func run() error {
	addr := flag.String("addr", "127.0.0.1:4450", "plain HTTP listener: the metadata and webhooks, and behind a TLS proxy the whole app")
	pages := flag.String("tls-addr", "127.0.0.1:4451", "HTTPS listener for the app's pages on this machine; unused with -public-url")
	cert := flag.String("tls-cert", "", "certificate file for -tls-addr; a self-signed one is made when empty")
	key := flag.String("tls-key", "", "key file for -tls-cert")
	public := flag.String("public-url", "", "https origin the app is served at through a proxy, for example https://apps.example.com")
	webhook := flag.String("webhook-url", "", "origin that forwards /webhooks/ to -addr: public https, or this machine in development; defaults to the app's own")
	name := flag.String("name", "Sample app", "name shown to the store owner")
	handle := flag.String("handle", "sample_app", "metafield namespace handle; empty for none")
	scopes := flag.String("scopes", "products.read inventory.read orders.read customers.read", "the most the app may ask for, separated by spaces")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	development := os.Getenv("APP_ENV") == "development"
	cfg := externalappstub.Config{
		Name: *name, Handle: *handle, Scopes: strings.Fields(*scopes), Development: development, Logger: logger,
		PublicURL: strings.TrimSuffix(*public, "/"), WebhookURL: strings.TrimSuffix(*webhook, "/"),
	}
	local := cfg.PublicURL == ""
	if local {
		if !development {
			return errors.New("set -public-url, or APP_ENV=development to run on this machine only")
		}
		port, err := loopbackPort(*addr)
		if err != nil {
			return err
		}
		tlsPort, err := loopbackPort(*pages)
		if err != nil {
			return err
		}
		cfg.ClientID = "http://localhost:" + port + externalappstub.MetadataPath
		cfg.PublicURL = "https://localhost:" + tlsPort
		if cfg.WebhookURL == "" {
			cfg.WebhookURL = "http://localhost:" + port
		}
	} else {
		cfg.ClientID = cfg.PublicURL + externalappstub.MetadataPath
		if cfg.WebhookURL == "" {
			cfg.WebhookURL = cfg.PublicURL
		}
	}
	app, err := externalappstub.New(cfg)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() error { app.Run(ctx); return nil })
	plain := app.Handler()
	if local {
		plain = withoutPages(app.Handler(), cfg.PublicURL)
		certificate, err := certificate(*cert, *key)
		if err != nil {
			return err
		}
		serve(ctx, group, &http.Server{Addr: *pages, Handler: app.Handler(), TLSConfig: &tls.Config{Certificates: []tls.Certificate{certificate}}})
	}
	serve(ctx, group, &http.Server{Addr: *addr, Handler: plain})
	fmt.Printf("App address (client_id): %s\nApp pages:               %s\n", cfg.ClientID, cfg.PublicURL)
	fmt.Printf("Events:                  %s%s<id>\n", cfg.WebhookURL, externalappstub.WebhookPath)
	return group.Wait()
}

func loopbackPort(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return "", fmt.Errorf("%q must be a loopback address such as 127.0.0.1:4450", address)
	}
	return port, nil
}

func serve(ctx context.Context, group *errgroup.Group, s *http.Server) {
	s.ReadHeaderTimeout, s.ReadTimeout, s.WriteTimeout = 5*time.Second, 10*time.Second, time.Minute
	group.Go(func() error {
		var err error
		if s.TLSConfig != nil {
			err = s.ListenAndServeTLS("", "")
		} else {
			err = s.ListenAndServe()
		}
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	})
	group.Go(func() error {
		<-ctx.Done()
		wait, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return s.Shutdown(wait)
	})
}

// withoutPages keeps the app's pages off plain HTTP: their session cookie is for HTTPS only.
func withoutPages(next http.Handler, pages string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == externalappstub.MetadataPath || strings.HasPrefix(r.URL.Path, externalappstub.WebhookPath) {
			next.ServeHTTP(w, r)
			return
		}
		http.Redirect(w, r, pages+r.URL.RequestURI(), http.StatusFound)
	})
}

// certificate makes a key pair for localhost when none is given. It lives as long as the process.
func certificate(cert, key string) (tls.Certificate, error) {
	if cert != "" {
		return tls.LoadX509KeyPair(cert, key)
	}
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	raw, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "localhost"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(0, 1, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}, &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "localhost"}}, &private.PublicKey, private)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: private}, nil
}
