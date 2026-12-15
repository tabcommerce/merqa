package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
)

func TestStoreKeys(t *testing.T) {
	var buf bytes.Buffer
	if err := storeKeys(&buf); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, line := range strings.Fields(buf.String()) {
		k, v, _ := strings.Cut(line, "=")
		env[k] = v
	}
	decode := func(key string) []byte {
		v, err := base64.StdEncoding.DecodeString(env[key])
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if len(env) != 14 || len(env["ADMIN_SETUP_TOKEN"]) != 64 || len(decode("SEALING_KEY")) != 64 || !bytes.Equal(decode("SEALING_KEY")[32:], decode("STOREFRONT_SEALING_PUBLIC_KEY")) {
		t.Fatal("incomplete credentials")
	}
	for _, p := range []string{"ADMIN", "STOREFRONT"} {
		if !bytes.Equal(ed25519.NewKeyFromSeed(decode(p + "_PAYMENTS_SIGNING_SEED"))[32:], decode("PAYMENTS_"+p+"_VERIFY_KEY")) {
			t.Fatal(p)
		}
	}
}
