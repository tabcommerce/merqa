package main

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/platform/sealedbox"
)

// Build an installed executable outside go-build so neither the development
// resolver nor the test runner can supply an implicit sibling.
func isolatedServer(t *testing.T) func(*pgxpool.Pool, ...string) *exec.Cmd {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "merqa-server")
	if b, err := exec.Command("go", "build", "-trimpath", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, b)
	}
	migrations, err := filepath.Abs("../../../../db/migrations")
	if err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return func(db *pgxpool.Pool, args ...string) *exec.Cmd {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + dir,
			"HOME=" + dir,
			"POSTGRES_DSN=" + db.Config().ConnString(),
			"MIGRATIONS_DIR=" + migrations,
			"SEALING_KEY=" + key.Encode(),
			"STOREFRONT_SEALING_PUBLIC_KEY=" + key.Public().Encode(),
			"APP_ENV=development",
			"ASSETS_DIR=" + dir,
			"ASSETS_BASE_URL=http://assets.test",
			"ADMIN_ORIGIN=http://admin.test",
			"STOREFRONT_ORIGIN=http://{handle}.store.test",
			"PREVIEW_ORIGIN=http://{token}.preview.test",
			"PREVIEW_DOMAIN=preview.test",
			"MERQA_STOREFRONT_HOSTS=shop.test",
			"MERQA_ADMIN_HOSTS=admin.test",
			"LISTEN_ADDR=127.0.0.1:0",
		}
		return cmd
	}
}

func unmigratedDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	owner := pgtest.Pool(t)
	name := "exit_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := owner.Exec(t.Context(), "CREATE DATABASE "+name+" TEMPLATE template0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := owner.Exec(context.Background(), "DROP DATABASE "+name); err != nil {
			t.Error(err)
		}
	})
	dsn, err := url.Parse(owner.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	dsn.Path = "/" + name
	db, err := pgxpool.New(t.Context(), dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func TestMigrateExportRestoreNeedNoClosedComponents(t *testing.T) {
	server := isolatedServer(t)
	run := func(db *pgxpool.Pool, args ...string) {
		t.Helper()
		if b, err := server(db, args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v: %s", args, err, b)
		}
	}
	src, dst := unmigratedDatabase(t), unmigratedDatabase(t)
	run(src, "migrate", "up")
	run(dst, "migrate", "up")
	id := pgtest.Store(t, src)
	if _, err := src.Exec(t.Context(), "INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(81,'Tea','tea','active','simple')"); err != nil {
		t.Fatal(err)
	}
	run(src, "store", "export", "--out", "shop.zip")
	run(dst, "store", "restore", "--in", "shop.zip")
	var restored uuid.UUID
	var title string
	if err := dst.QueryRow(t.Context(), "SELECT store_id,title FROM store_identity CROSS JOIN commerce.products WHERE id=81").Scan(&restored, &title); err != nil || restored != id || title != "Tea" {
		t.Fatalf("restored store %s product %q: %v", restored, title, err)
	}
}

func TestServeNamesTheMissingComponent(t *testing.T) {
	server := isolatedServer(t)
	db := pgtest.PristinePool(t)
	pgtest.Store(t, db)
	check := func(cmd *exec.Cmd, want string) {
		t.Helper()
		b, err := cmd.CombinedOutput()
		if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() <= 0 || !strings.Contains(string(b), want) || strings.Contains(string(b), "panic:") {
			t.Fatalf("expected clean refusal naming %q: %v: %s", want, err, b)
		}
	}
	check(server(db, "serve"), "merqa-render unavailable")
	// Supply only a handshake fixture to exercise configured admin validation.
	cmd := server(db, "serve")
	d, err := json.Marshal(renderworker.Runtime())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmd.Dir, "merqa-render"), []byte("#!/bin/sh\necho '"+string(d)+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(cmd.Env, "ADMIN_DIST_DIR="+filepath.Join(cmd.Dir, "admin", "dist"))
	check(cmd, "ADMIN_DIST_DIR")
}
