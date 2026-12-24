package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tabcommerce.io/platform/externalapp"
)

func TestPack(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "publisher.key")
	var public, packageBytes bytes.Buffer
	if err := run([]string{"-generate-key", "-key", key}, &public); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-generate-key", "-key", key}, &public); err == nil {
		t.Fatal("overwrote existing key")
	}
	info, err := os.Stat(key)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("seed permissions")
	}
	src := filepath.Join(dir, "extension")
	if err := os.MkdirAll(filepath.Join(src, "checkout"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(src, "checkout", "info.txt")
	if err := os.WriteFile(path, []byte("Ready"), 0600); err != nil {
		t.Fatal(err)
	}
	const id = "https://app.example.com/client.json"
	args := []string{"-key", key, "-dir", src, "-client-id", id, "-sequence", "2", "-version", "1.0.1", "-asset-url", "https://cdn.example.com/app/1.0.1"}
	if err := run(args, &packageBytes); err != nil {
		t.Fatal(err)
	}
	reg := externalapp.Registry{URL: "https://app.example.com/latest.json", PublicKey: strings.TrimSpace(public.String())}
	r, err := externalapp.VerifyRelease(packageBytes.Bytes(), reg, id, false)
	if err != nil || r.Files["checkout/info.txt"] != "Ready" || r.Sequence != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	if err := os.Symlink(key, filepath.Join(src, "checkout", "other.txt")); err != nil {
		t.Fatal(err)
	}
	if err := run(args, &packageBytes); err == nil {
		t.Fatal("included symbolic link")
	}
}
