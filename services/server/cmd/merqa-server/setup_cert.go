package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/mholt/acmez/v3"
	"github.com/mholt/acmez/v3/acme"
)

// Only the transient setup listener needs an IP certificate. Domain renewal
// stays with the normal server's autocert manager.
type ipChallenge struct {
	mu          sync.RWMutex
	path, proof string
}

func (s *ipChallenge) set(path, proof string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.path, s.proof = path, proof
}
func (s *ipChallenge) Present(_ context.Context, c acme.Challenge) error {
	s.set(c.HTTP01ResourcePath(), c.KeyAuthorization)
	return nil
}
func (s *ipChallenge) CleanUp(_ context.Context, _ acme.Challenge) error { s.set("", ""); return nil }
func (s *ipChallenge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	path, proof := s.path, s.proof
	s.mu.RUnlock()
	if path == "" || r.Method != "GET" || r.URL.Path != path {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write([]byte(proof))
}

func issueSetupCertificate(ctx context.Context, args []string) error {
	if len(args) != 2 {
		return errors.New("expected setup-cert IP new-pem-file")
	}
	ip, err := netip.ParseAddr(args[0])
	if err != nil || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is4In6() {
		return errors.New("expected public server IP")
	}
	ln, err := net.Listen("tcp", ":80")
	if err != nil {
		return err
	}
	dir := os.Getenv("MERQA_ACME_DIRECTORY_URL")
	if dir == "" {
		dir = "https://acme-v02.api.letsencrypt.org/directory"
	}
	return obtainIPCert(ctx, ip.String(), dir, ln, args[1])
}

func obtainIPCert(ctx context.Context, ip, dir string, ln net.Listener, dest string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	solver := new(ipChallenge)
	srv := &http.Server{Handler: solver, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second}
	defer srv.Close()
	go func() {
		if err := srv.Serve(ln); err != nil {
			cancel()
		}
	}()
	client := acmez.Client{Client: &acme.Client{Directory: dir}, ChallengeSolvers: map[string]acmez.Solver{acme.ChallengeTypeHTTP01: solver}}
	acctKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	account, err := client.NewAccount(ctx, acme.Account{TermsOfServiceAgreed: true, PrivateKey: acctKey})
	if err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	csr, err := acmez.NewCSR(key, []string{ip})
	if err != nil {
		return err
	}
	params, err := acmez.OrderParametersFromCSR(account, csr)
	if err != nil {
		return err
	}
	params.Profile = "shortlived"
	certs, err := client.ObtainCertificate(ctx, params)
	if err != nil {
		return err
	}
	if len(certs) == 0 {
		return errors.New("missing setup certificate")
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	pair, err := tls.X509KeyPair(certs[0].ChainPEM, keyPEM)
	if err != nil {
		return err
	}
	if err = pair.Leaf.VerifyHostname(ip); err != nil {
		return err
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = out.Write(append(certs[0].ChainPEM, keyPEM...)); err != nil {
		out.Close()
		os.Remove(dest)
		return err
	}
	return out.Close()
}
