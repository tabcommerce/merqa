package sealedbox

import (
	"encoding/base64"
	"testing"
)

func TestOnlyTheMatchingKeyOpens(t *testing.T) {
	storefront, _ := GenerateKey()
	api, _ := GenerateKey()
	sealed, err := storefront.Public().Seal([]byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := storefront.Open(sealed); err != nil || string(got) != "secret" {
		t.Fatalf("open = %q, %v", got, err)
	}
	if _, err := api.Open(sealed); err == nil {
		t.Fatal("another service's key opened the box")
	}
	parsed, err := ParsePrivateKey(storefront.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := parsed.Open(sealed); err != nil || string(got) != "secret" {
		t.Fatal("round-tripped key cannot open")
	}
	if _, err := ParsePublicKey(storefront.Public().Encode()); err != nil {
		t.Fatal(err)
	}
}

// Publics lists a keyring's public keys, current first (Jobs publishes them for the Storefront); an all-zero
// public key is refused.
func TestPublicsAndZeroKey(t *testing.T) {
	a, _ := GenerateKey()
	c, _ := GenerateKey()
	rotated := c.WithPrevious(a)
	if publics := rotated.Publics(); len(publics) != 2 || publics[0] != c.Public() || publics[1] != a.Public() {
		t.Fatalf("publics %v", publics)
	}
	if _, err := ParsePublicKey(base64.StdEncoding.EncodeToString(make([]byte, 32))); err == nil {
		t.Fatal("an all-zero public key was accepted")
	}
}
