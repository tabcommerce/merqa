package sealedbox

import (
	"encoding/base64"
	"testing"
)

func TestParsePrivateKeyRejectsMismatchedPublicHalf(t *testing.T) {
	k1, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	k2, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	raw := append(append([]byte(nil), k1.private[:]...), k2.public[:]...)
	if _, err := ParsePrivateKey(base64.StdEncoding.EncodeToString(raw)); err == nil {
		t.Fatal("expected ParsePrivateKey to reject mismatched public key half")
	}
}
