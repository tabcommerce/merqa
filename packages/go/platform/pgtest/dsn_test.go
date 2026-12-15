package pgtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Without PROJECTW_TEST_DSN the worktree's embedded server is the test database
// (pnpm test:db writes its DSN); the local-only checks still apply.
func TestDSNFromWorktreeFile(t *testing.T) {
	t.Setenv(OverrideEnv, "")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.work"), []byte("go 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(root, "services", "api")
	if err := os.MkdirAll(filepath.Join(root, "tmp", "pgtest"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(pkg)
	write := func(dsn string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "tmp", "pgtest", "dsn"), []byte(dsn+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := DSN(); err == nil || !strings.Contains(err.Error(), "pnpm test:db") {
		t.Fatalf("no server yet: %v", err)
	}
	local := "postgres://postgres:postgres@127.0.0.1:61234/projectw_test?sslmode=disable"
	write(local)
	if got, err := DSN(); err != nil || got != local {
		t.Fatalf("DSN() = %q, %v", got, err)
	}
	for _, bad := range []string{
		"postgres://postgres:postgres@192.168.10.249:5432/projectw_test?sslmode=disable",
		"postgres://postgres:postgres@127.0.0.1:61234/projectw?sslmode=disable",
	} {
		write(bad)
		if _, err := DSN(); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	// An explicit choice wins over the file.
	t.Setenv(OverrideEnv, "postgres://postgres:postgres@localhost:5432/projectw_test?sslmode=disable")
	if got, _ := DSN(); !strings.Contains(got, "localhost:5432") {
		t.Errorf("PROJECTW_TEST_DSN ignored: %s", got)
	}
}
