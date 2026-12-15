package main

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"os"
	"testing"
	"time"

	"tabcommerce.io/platform/externalapp"
)

func TestSignDirectory(t *testing.T) {
	dir := t.TempDir()
	input, out := dir+"/in", dir+"/out"
	if err := os.WriteFile(input, []byte(` {"version":1,"sequence":1,"issued_at":"2026-01-01T00:00:00Z","expires_at":"2026-01-05T00:00:00Z","entries":[],"revoked":[]} `), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{input, out}
	keys := map[string]ed25519.PublicKey{}
	for _, id := range []string{"old", "new"} {
		pub, key, _ := ed25519.GenerateKey(nil)
		keys[id] = pub
		der, _ := x509.MarshalPKCS8PrivateKey(key)
		path := dir + "/" + id
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600); err != nil {
			t.Fatal(err)
		}
		args = append(args, id, path)
	}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	for id, pub := range keys {
		if _, err := externalapp.VerifyDirectory(t.Context(), b, map[string]ed25519.PublicKey{id: pub}, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	if run(args) == nil {
		t.Fatal("overwrote existing output")
	}
	if run([]string{input, dir + "/bad", "test", input}) == nil {
		t.Fatal("accepted invalid key")
	}
	args[1] = dir + "/invalid"
	if err := os.WriteFile(input, []byte(`{"version":1,"sequence":1,"issued_at":"2026-01-01T00:00:00Z","expires_at":"2026-01-05T00:00:00Z","entries":[],"themes":[{}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if run(args) == nil {
		t.Fatal("signed invalid theme")
	}
}
