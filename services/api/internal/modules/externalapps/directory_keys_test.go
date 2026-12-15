package externalapps

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"maps"
	"testing"
	"time"

	"tabcommerce.io/platform/externalapp"
)

func TestDirectorySignedByHost(t *testing.T) {
	old, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pub, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	const id = "merqa-directory-2026a"
	encode := base64.StdEncoding.EncodeToString
	keys := mustDirectoryKeys("old=" + encode(old) + "," + id + "=" + encode(pub))
	if len(keys) != 2 || !old.Equal(keys["old"]) {
		t.Fatal("missing rotation key")
	}

	// Host signs the original JSON bytes, then encodes payload and signature
	// with unpadded base64url. Its configured key ID passes through verbatim.
	payload := []byte(`{"version":1,"sequence":5,"issued_at":"2026-12-01T00:00:00Z","expires_at":"2026-12-15T00:00:00Z","entries":[],"revoked":[],"themes":[]}`)
	enc := base64.RawURLEncoding.EncodeToString
	sig := map[string]string{"key_id": id, "alg": "ed25519", "sig": enc(ed25519.Sign(private, payload))}
	envelope, err := json.Marshal(map[string]any{"payload": enc(payload), "signatures": []map[string]string{sig}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	doc, err := externalapp.VerifyDirectory(t.Context(), envelope, keys, now)
	if err != nil || doc.Sequence != 5 {
		t.Fatal(doc, err)
	}
	if _, err := externalapp.VerifyDirectory(t.Context(), envelope, mustDirectoryKeys("other="+encode(pub)), now); err == nil {
		t.Fatal("accepted the same key under a different ID")
	}
}

func TestDirectoryUsesOnlyLinkedKeys(t *testing.T) {
	t.Setenv("MERQA_DIRECTORY_KEYS", "unexpected=invalid")
	s := New(nil, issuer, time.Now).WithDirectory("https://example.com/directory")
	want := mustDirectoryKeys(directoryKeyList)
	if !maps.EqualFunc(s.directory.keys, want, func(a, b ed25519.PublicKey) bool { return a.Equal(b) }) {
		t.Fatal("directory trust differs from the engine build")
	}
}

func TestInvalidDirectoryBuildKeys(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString
	key := b64(pub)
	good := "test=" + key
	if len(mustDirectoryKeys("")) != 0 {
		t.Fatal("unexpected default key")
	}
	for name, value := range map[string]string{
		"missing ID":        "=" + key,
		"duplicate":         good + "," + good,
		"missing separator": "test",
		"empty key":         "test=",
		"bad base64":        "test=!!!",
		"short":             "test=YQ==",
		"invalid ID":        "bad id=" + key,
		"newline":           good + "\n",
		"trailing comma":    good + ",",
		"bad second key":    good + ",other=bad",
		"small order":       "test=" + b64(make([]byte, 32)),
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("malformed list accepted")
				}
			}()
			mustDirectoryKeys(value)
		})
	}
}
