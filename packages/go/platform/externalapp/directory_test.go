package externalapp

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"
)

const catalog = `{"version":1,"sequence":42,"issued_at":"2026-12-01T00:00:00Z","expires_at":"2027-01-01T00:00:00Z","entries":[{"client_id":"https://example.com/client","handle":"hello","name":"Hello","publisher":{"name":"Example","url":"https://example.com"},"category":"tools","summary":{"en":"Hi"},"listing_url":"https://example.com/list"}],"revoked":[]}`

var checkTime = time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

func signed(body string, keys map[string]ed25519.PrivateKey) []byte {
	enc := base64.RawURLEncoding.EncodeToString
	var sigs []map[string]string
	for id, k := range keys {
		sigs = append(sigs, map[string]string{"key_id": id, "alg": "ed25519", "sig": enc(ed25519.Sign(k, []byte(body)))})
	}
	b, _ := json.Marshal(map[string]any{"payload": enc([]byte(body)), "signatures": sigs})
	return b
}

func TestDirectoryRejectsTamperedCatalog(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	keys := map[string]ed25519.PrivateKey{"known": key}
	reject := func(b []byte) {
		t.Helper()
		if _, err := VerifyDirectory(t.Context(), b, map[string]ed25519.PublicKey{"known": pub}, checkTime); err == nil {
			t.Errorf("accepted %.80s", b)
		}
	}
	for _, name := range []string{"Hello", "Example"} {
		reject(signed(strings.Replace(catalog, name, "D\u202emo", 1), keys))
	}
	b := signed(catalog, keys)
	for _, p := range [][2]string{{"known", "other"}, {"ed25519", "other"}, {`"sig":"`, `"sig":"x`}, {"eyJ", "fyJ"}} {
		reject(bytes.ReplaceAll(b, []byte(p[0]), []byte(p[1])))
	}
	for _, p := range [][2]string{{"42", "0"}, {"42", `42,"sequence":43`}, {"version\":1", "version\":2"}, {"2027-01-01", "2026-12-10"}, {"2027-01-01", "2027-02-01"}, {"2026-12-01", "2026-12-11"}, {"Hi", strings.Repeat("x", 281)}, {"https://example.com/client", "http://localhost/client"}, {`"revoked":[]`, `"revoked":["https://example.com/client"]`}, {"https://example.com/list", "javascript:alert(1)"}} {
		reject(signed(strings.Replace(catalog, p[0], p[1], 1), keys))
	}
}

func TestDirectoryKeyRotation(t *testing.T) {
	old, a, _ := ed25519.GenerateKey(nil)
	next, b, _ := ed25519.GenerateKey(nil)
	dual := signed(catalog, map[string]ed25519.PrivateKey{"old": a, "new": b})
	for id, p := range map[string]ed25519.PublicKey{"old": old, "new": next} {
		if _, err := VerifyDirectory(t.Context(), dual, map[string]ed25519.PublicKey{id: p}, checkTime); err != nil {
			t.Fatal(err)
		}
	}
	for id, k := range map[string]ed25519.PrivateKey{"old": a, "new": b} {
		_, err := VerifyDirectory(t.Context(), signed(catalog, map[string]ed25519.PrivateKey{id: k}), map[string]ed25519.PublicKey{"new": next}, checkTime)
		if (err == nil) != (id == "new") {
			t.Fatal(id, err)
		}
	}
}

func TestDirectoryIconIsReencoded(t *testing.T) {
	bitmap := func(n int) string {
		var b bytes.Buffer
		png.Encode(&b, image.NewRGBA(image.Rect(0, 0, n, 1)))
		b.WriteString("<svg>")
		return base64.StdEncoding.EncodeToString(b.Bytes())
	}
	for _, tc := range []struct {
		mime, data string
		ok         bool
	}{
		{"image/png", bitmap(1), true}, {"image/webp", "UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA", true},
		{"image/png", bitmap(257), false}, {"image/svg+xml", bitmap(1), false}, {"image/png", "PHN2Zz4=", false}, {"image/png", bitmap(1) + strings.Repeat("A", 50000), false},
	} {
		out := directoryIcon(map[string]any{"media_type": tc.mime, "data": tc.data})
		_, err := png.Decode(bytes.NewReader(out))
		if (err == nil) != tc.ok || bytes.Contains(out, []byte("<svg>")) {
			t.Errorf("%s %v", tc.mime, err)
		}
	}
}

func TestDirectoryStructure(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	keys := map[string]ed25519.PrivateKey{"known": key}
	entry := catalog[strings.Index(catalog, `{"client_id"`):strings.Index(catalog, `],"revoked"`)]
	other := strings.Replace(entry, "/client", "/other", 1)
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"duplicate handle", strings.Replace(catalog, entry, entry+","+other, 1), false},
		{"duplicate client", strings.Replace(catalog, entry, entry+","+strings.Replace(entry, "hello", "world", 1), 1), false},
		{"unknown", strings.Replace(catalog, "{", `{"future":true,`, 1), true},
		{"5 minute skew", strings.Replace(catalog, "12-01T00:00", "12-10T00:05", 1), true},
		{"invalid RFC3339", strings.Replace(catalog, "T00:00:00Z", "T0:00:00Z", 1), false},
		{"invalid UTC", strings.Replace(catalog, "Z", "+03:00", 1), false},
		{"bad icon", strings.Replace(catalog, entry, `{"icon":{"media_type":"image/svg+xml"},`+entry[1:], 1), true},
		{"revoked limit", strings.Replace(catalog, "[]", "["+strings.Repeat(`"https://example.com/old",`, 500)+`"https://example.com/old"]`, 1), false},
	} {
		_, err := VerifyDirectory(t.Context(), signed(tc.body, keys), map[string]ed25519.PublicKey{"known": pub}, checkTime)
		if (err == nil) != tc.valid {
			t.Error(tc.name, err)
		}
	}
}

func TestDirectoryCategoryFallback(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	for _, category := range []string{"accounting", "shipping", "marketing", "sales", "inventory", "customer_service", "analytics", "utilities", "future", "", "Marketing"} {
		want := category
		switch category {
		case "future", "", "Marketing":
			want = "other"
		}
		raw := signed(strings.Replace(catalog, "tools", category, 1), map[string]ed25519.PrivateKey{"known": key})
		doc, err := VerifyDirectory(t.Context(), raw, map[string]ed25519.PublicKey{"known": pub}, checkTime)
		if err != nil || len(doc.Entries) != 1 || doc.Entries[0].Category != want {
			t.Errorf("%q want %q, got %+v err=%v", category, want, doc.Entries, err)
		}
	}
}

func TestDirectoryDepth(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	sign := func(body string) string { return string(signed(body, map[string]ed25519.PrivateKey{"known": key})) }
	for _, depth := range []int{16, 17} {
		extra := strings.Repeat(`{"x":`, depth-1) + "0" + strings.Repeat("}", depth-1)
		add := func(body string) string { return `{"unknown":` + extra + "," + body[1:] }
		for _, raw := range []string{add(sign(catalog)), sign(add(catalog))} {
			_, err := VerifyDirectory(t.Context(), []byte(raw), map[string]ed25519.PublicKey{"known": pub}, checkTime)
			if (err == nil) != (depth == 16) {
				t.Errorf("depth %d: %v", depth, err)
			}
		}
	}
}

func TestDirectoryEnvelope(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	raw := string(signed(catalog, map[string]ed25519.PrivateKey{"known": key}))
	for _, bad := range []string{
		raw + "{}",
		strings.Replace(raw, "payload", "Payload", 1),
		strings.Replace(raw, `"payload":`, `"payl\u006fad":"","payload":`, 1),
		strings.Replace(raw, `"alg":`, `"alg":"other","alg":`, 1),
		`{"unknown":{"a":1,"a":2},` + raw[1:],
	} {
		if _, err := VerifyDirectory(t.Context(), []byte(bad), map[string]ed25519.PublicKey{"known": pub}, checkTime); err == nil {
			t.Errorf("accepted %.80s", bad)
		}
	}
}

func TestDirectoryThemeValidation(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	const item = `{"id":"7bd39b5e-895d-4c48-b637-e75fff1a57d7","name":"Maison","handle":"maison","description":{"en":"Design"},"demo_url":"https://demo.example.com","cover":{"url":"https://example.com/cover","size":800,"media_type":"image/jpeg","sha256":"HASH"},"release":{"id":"1340eb7a-8f12-4045-89d0-e6af6b38d55c","sequence":2,"version":"2.0","min_schema":45,"notes":{"en":"More"},"package":{"url":"https://example.com/package","size":54321,"sha256":"HASH"}}}`
	theme := strings.ReplaceAll(item, "HASH", strings.Repeat("a", 64))
	verify := func(items string) error {
		body := strings.TrimSuffix(catalog, "}") + `,"themes":[` + items + `]}`
		_, err := VerifyDirectory(t.Context(), signed(body, map[string]ed25519.PrivateKey{"test": key}), map[string]ed25519.PublicKey{"test": pub}, checkTime)
		return err
	}
	if err := verify(theme); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{theme + "," + theme, strings.Repeat(theme+",", 200) + theme, item, strings.Replace(theme, "https://example.com/package", "http://localhost", 1), strings.Replace(theme, "54321", "67108865", 1), strings.Replace(theme, "800,", "0,", 1), strings.Replace(theme, "45,", "-1,", 1), strings.Replace(theme, "image/jpeg", "image/svg+xml", 1), strings.Replace(theme, "1340eb7a", "invalid", 1)} {
		if verify(bad) == nil {
			t.Errorf("accepted %.80s", bad)
		}
	}
}
