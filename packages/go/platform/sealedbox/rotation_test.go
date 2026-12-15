package sealedbox

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/nacl/box"
)

func legacySeal(t *testing.T, k PublicKey, plain string) []byte {
	t.Helper()
	public := [32]byte(k)
	out, err := box.SealAnonymous(nil, []byte(plain), &public, nil)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// PLT-15: after the sealing key is replaced, boxes sealed for the old key (versioned or written
// before versions existed) still open while the old key is listed as previous.
func TestOpenReadsVersionedAndLegacyBoxesWithPreviousKeys(t *testing.T) {
	old, _ := GenerateKey()
	current, _ := GenerateKey()
	ring := current.WithPrevious(old)

	defer WriteVersioned(false)
	WriteVersioned(true)
	versionedOld, err := old.Public().Seal([]byte("old secret"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(versionedOld, []byte(magic)) || !bytes.Equal(versionedOld[len(magic):len(magic)+4], old.Public().KeyID()) {
		t.Fatalf("versioned box does not start with the format and the key id: %x", versionedOld[:8])
	}
	versionedNew, _ := ring.Public().Seal([]byte("new secret"))
	WriteVersioned(false)
	legacyNew, _ := current.Public().Seal([]byte("legacy current"))
	if bytes.HasPrefix(legacyNew, []byte(magic)) {
		t.Fatal("legacy writes must stay unversioned until every reader is deployed")
	}

	for name, c := range map[string]struct {
		box  []byte
		want string
	}{
		"versioned for the previous key": {versionedOld, "old secret"},
		"versioned for the current key":  {versionedNew, "new secret"},
		"legacy for the previous key":    {legacySeal(t, old.Public(), "legacy old"), "legacy old"},
		"legacy for the current key":     {legacyNew, "legacy current"},
	} {
		got, err := ring.Open(c.box)
		if err != nil || string(got) != c.want {
			t.Errorf("%s: open = %q, %v", name, got, err)
		}
	}
	if _, err := current.Open(versionedOld); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("without the previous key: %v, want ErrUnknownKey", err)
	}
	if ring.Public() != current.Public() {
		t.Fatal("writes must use the current key")
	}
}

func TestOpenTellsUnknownKeyFromCorruption(t *testing.T) {
	k, _ := GenerateKey()
	defer WriteVersioned(false)
	WriteVersioned(true)
	sealed, _ := k.Public().Seal([]byte("secret"))
	damaged := bytes.Clone(sealed)
	damaged[len(damaged)-1] ^= 1
	if _, err := k.Open(damaged); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("damaged versioned box: %v, want ErrCorrupt", err)
	}
	legacy := legacySeal(t, k.Public(), "secret")
	legacy[len(legacy)-1] ^= 1
	if _, err := k.Open(legacy); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("damaged legacy box: %v, want ErrCorrupt", err)
	}
	if _, err := k.Open([]byte("short")); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("short box: %v, want ErrCorrupt", err)
	}
}

func TestParseKeyringRefusesBadPreviousKey(t *testing.T) {
	current, _ := GenerateKey()
	old, _ := GenerateKey()
	ring, err := ParseKeyring(current.Encode(), " "+old.Encode()+" , ")
	if err != nil {
		t.Fatal(err)
	}
	sealed := legacySeal(t, old.Public(), "x")
	if got, err := ring.Open(sealed); err != nil || string(got) != "x" {
		t.Fatalf("previous key from the list: %q, %v", got, err)
	}
	if ring, err := ParseKeyring(current.Encode(), ""); err != nil || len(ring.previous) != 0 {
		t.Fatalf("no previous keys: %v", err)
	}
	if _, err := ParseKeyring(current.Encode(), old.Encode()+",not-a-key"); err == nil || !strings.Contains(err.Error(), "previous key 2") {
		t.Fatalf("bad previous key: %v", err)
	}
	if _, err := ParseKeyring(current.Encode(), current.Encode()); err == nil {
		t.Fatal("the current key listed as previous was accepted")
	}
}
