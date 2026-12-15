package bootstrap

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
)

var errUnknownName = errors.New("unconfigured TLS name")

func (p hostPolicy) allowed(ctx context.Context, name string) bool {
	return len(name) <= 253 && ugcDNSName.MatchString(name) && strings.Contains(name, ".") && (p.admin[name] || p.store[name] || name == p.preview.Host || p.custom != nil && p.custom(ctx, name))
}

func (p hostPolicy) redirect(w http.ResponseWriter, r *http.Request) {
	name := hostName(r.Host)
	if !p.allowed(r.Context(), name) {
		http.Error(w, "unknown host", http.StatusMisdirectedRequest)
		return
	}
	http.Redirect(w, r, "https://"+name+r.URL.RequestURI(), http.StatusPermanentRedirect)
}

// autocert's HostPolicy alone does not guard cache hits or scheduled renewals.
// Check before every handshake and every ACME exchange, including renewals.
type domainTransport struct {
	hosts hostPolicy
	name  string
}

func (d domainTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !d.hosts.allowed(req.Context(), d.name) {
		return nil, errUnknownName
	}
	return http.DefaultTransport.RoundTrip(req)
}

func (p hostPolicy) automaticTLS(dir string) *tls.Config {
	var managers sync.Map
	return &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1", acme.ALPNProto},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			name := strings.ToLower(hello.ServerName)
			if !p.allowed(hello.Context(), name) {
				return nil, errUnknownName
			}
			m, ok := managers.Load(name)
			if !ok {
				m, _ = managers.LoadOrStore(name, &autocert.Manager{
					Prompt: autocert.AcceptTOS, Cache: autocert.DirCache(dir), HostPolicy: autocert.HostWhitelist(name),
					Client: &acme.Client{DirectoryURL: os.Getenv("MERQA_ACME_DIRECTORY_URL"), HTTPClient: &http.Client{Transport: domainTransport{p, name}}},
				})
			}
			// The first validated handshake may wait for issuance beyond the HTTP header timeout.
			if !ok {
				if err := hello.Conn.SetDeadline(time.Now().Add(60 * time.Second)); err != nil {
					return nil, err
				}
			}
			return m.(*autocert.Manager).GetCertificate(hello)
		}}
}

func listenSite(address string, admin bool, auto *tls.Config) (net.Listener, error) {
	if auto != nil {
		return tls.Listen("tcp", address, auto)
	}
	return webListener(address, admin)
}
