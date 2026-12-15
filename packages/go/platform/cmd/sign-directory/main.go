// Command sign-directory produces a detached-from-the-store signed envelope.
// Run offline with one or more Ed25519 PKCS#8 PEM files.
package main

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"

	"tabcommerce.io/platform/externalapp"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func readKey(path string) ed25519.PrivateKey {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	block, rest := pem.Decode(b)
	if block == nil || block.Type != "PRIVATE KEY" || len(rest) != 0 {
		return nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil
	}
	key, _ := parsed.(ed25519.PrivateKey)
	return key
}

func run(args []string) error {
	if len(args) < 4 || len(args)%2 != 0 {
		return errors.New("usage: sign-directory payload.json envelope.json key-id key.pem [key-id key.pem ...]")
	}
	raw, err := os.ReadFile(args[0])
	if err != nil || len(raw) > externalapp.MaxDirectoryBytes || externalapp.ValidateDirectoryPayload(raw) != nil {
		return errors.New("invalid directory payload")
	}
	enc := base64.RawURLEncoding.EncodeToString
	var signatures []map[string]string
	seen := map[string]bool{}
	for i := 2; i < len(args); i += 2 {
		id := args[i]
		if id == "" || seen[id] {
			return errors.New("missing or duplicate key ID")
		}
		seen[id] = true
		key := readKey(args[i+1])
		if key == nil {
			return errors.New("expected an Ed25519 PKCS#8 private key in PEM format")
		}
		signatures = append(signatures, map[string]string{"key_id": id, "alg": "ed25519", "sig": enc(ed25519.Sign(key, raw))})
	}
	b, err := json.Marshal(map[string]any{"payload": enc(raw), "signatures": signatures})
	if err != nil || len(b) > externalapp.MaxDirectoryBytes {
		return errors.New("invalid or oversized signed directory")
	}
	f, err := os.OpenFile(args[1], os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}
