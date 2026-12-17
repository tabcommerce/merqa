package bootstrap

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func adminDist(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"index.html": "shell", "assets/x.js": "asset"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestAdminFilesAndProbes(t *testing.T) {
	console, err := adminFiles(adminDist(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx, drain := context.WithCancel(context.Background())
	defer drain()
	var dbErr error
	h := routes(ctx, func(context.Context) error { return dbErr }, console)
	for _, tc := range []struct {
		method, path string
		code         int
		body, cache  string
	}{
		{"GET", "/", 200, "shell", "no-store"}, {"GET", "/store/1/orders", 200, "shell", "no-store"},
		{"GET", "/assets/x.js", 200, "asset", "public, max-age=31536000, immutable"}, {"GET", "/assets/missing", 404, "", ""},
		{"POST", "/store/1/orders", 405, "", ""}, {"GET", "/healthz", 204, "", ""}, {"GET", "/readyz", 200, "", ""},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.code || tc.body != "" && w.Body.String() != tc.body || w.Header().Get("Cache-Control") != tc.cache {
			t.Errorf("%s %s: %d %q %v", tc.method, tc.path, w.Code, w.Body.String(), w.Header())
		}
		// Only the Admin may frame its console: a storefront page cannot overlay it.
		if tc.body == "shell" && (w.Header().Get("Content-Security-Policy") != "frame-ancestors 'self'" || w.Header().Get("X-Frame-Options") != "SAMEORIGIN") {
			t.Errorf("%s: console may be framed: %v", tc.path, w.Header())
		}
	}
	dbErr = errors.New("offline")
	for range 2 {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
		if w.Code != 503 {
			t.Fatal(w.Code)
		}
		dbErr = nil
		drain()
	}
	// A worker mounts no surface.
	w := httptest.NewRecorder()
	routes(ctx, func(context.Context) error { return nil }, nil).ServeHTTP(w, httptest.NewRequest("GET", "/orders", nil))
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestChildEnvironment(t *testing.T) {
	// The operator's CA bundle paths reach the child, so provider calls trust the same roots as the parent.
	// Nothing that names a proxy, a key or another service's settings does.
	env := []string{"PAYMENTS_DB_ROLE=x", "PATH=/bin", "TZ=UTC", "LOG_LEVEL=debug", "MERQA_STORE_ID=x", "SSL_CERT_FILE=/ca/bundle.pem", "SSL_CERT_DIR=/ca/certs", "PAYMENTS_JOBS_VERIFY_KEY=test-public",
		"HOME=/x", "POSTGRES_DSN=x", "SEALING_KEY=x", "SEALING_KEY_PREVIOUS=x", "ADMIN_PAYMENTS_SIGNING_SEED=x", "STOREFRONT_PAYMENTS_SIGNING_SEED=x", "JOBS_PAYMENTS_SIGNING_SEED=x",
		"SSL_CERT=x", "SSL_CERT_FILE_EXTRA=x", "SSL_KEY_FILE=x", "SSLKEYLOGFILE=/x", "HTTPS_PROXY=http://x", "NODE_EXTRA_CA_CERTS=/x"}
	if got := childEnv("payments", env); !reflect.DeepEqual(got, env[:8]) {
		t.Fatalf("payments environment: %v", got)
	}
}

func TestRoleSelection(t *testing.T) {
	t.Setenv("MERQA_ROLE", "")
	for _, role := range []string{"all", "web", "worker"} {
		got, err := parseRole([]string{"--role", role})
		if err != nil || got != role {
			t.Fatalf("role %s: %s %v", role, got, err)
		}
	}
	for _, tc := range []struct {
		env, want string
		args      []string
	}{{"", "all", nil}, {"worker", "worker", nil}, {"web", "all", []string{"--role", "all"}}, {"bad", "", nil}} {
		t.Setenv("MERQA_ROLE", tc.env)
		got, err := parseRole(tc.args)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Fatalf("env %q args %v: got %q %v", tc.env, tc.args, got, err)
		}
	}
}
