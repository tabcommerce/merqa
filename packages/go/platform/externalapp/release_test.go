package externalapp

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func testRelease(t *testing.T) (Release, Registry, ed25519.PrivateKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	r := Release{ClientID: id, Sequence: 1, Version: "1.0.0-rc.2", AssetURL: "https://cdn.example.org/app/", Files: map[string]string{
		"blocks/welcome.liquid":   "<script src=\"app.js\"></script>{% render 'welcome' %}",
		"snippets/welcome.liquid": "{{ product.title }}",
		"schema/welcome.json":     "{}", "locales/en.default.json": "{}", "checkout/note.txt": "Line 1\nLine 2",
	}}
	return r, Registry{URL: "https://registry.example.org/latest.json", PublicKey: base64.RawURLEncoding.EncodeToString(pub)}, key
}

func TestReleaseSignature(t *testing.T) {
	r, reg, key := testRelease(t)
	b, err := SignRelease(r, key, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := VerifyRelease(b, reg, id, false)
	if err != nil || !reflect.DeepEqual(got, r) {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := VerifyRelease(b, reg, id+"2", false); err == nil {
		t.Error("cross-client")
	}
	_, wrong, _ := testRelease(t)
	if _, err := VerifyRelease(b, wrong, id, false); err == nil {
		t.Error("wrong key")
	}
	payload, _ := json.Marshal(r)
	for _, s := range []string{
		strings.Replace(string(payload), `"version":`, `"version":"1","version":`, 1),
		strings.Replace(string(payload), `"version":`, `"extra":"1","version":`, 1),
		strings.Replace(string(payload), `"version":`, `"Version":`, 1),
		strings.Replace(string(payload), `"files":{`, `"files":{"checkout/note.txt":"dupe",`, 1),
		strings.Replace(string(payload), "blocks/welcome", "blocks/../welcome", 1),
		strings.Replace(string(payload), "https://cdn", "http://cdn", 1),
		string(payload) + "{}",
	} {
		raw := fmt.Sprintf(`{"payload":"%s","signature":"%s"}`, base64.RawURLEncoding.EncodeToString([]byte(s)), base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(s))))
		if _, err := VerifyRelease([]byte(raw), reg, id, false); err == nil {
			t.Errorf("accepted signed %s", s)
		}
	}
	for _, s := range []string{string(b) + "{}", strings.Replace(string(b), `"signature":`, `"signature":"","signature":`, 1), strings.Replace(string(b), `"payload":"`, `"payload":"ABCD`, 1), strings.Repeat(" ", MaxReleaseBytes+1)} {
		if _, err := VerifyRelease([]byte(s), reg, id, false); err == nil {
			t.Error("bad envelope accepted")
		}
	}
}

func TestReleaseBounds(t *testing.T) {
	r, _, key := testRelease(t)
	for _, files := range []map[string]string{
		nil, {"schema/hello.json": "{}"}, {"blocks/.liquid": "hi"}, {"blocks/../escape.liquid": "hi"}, {"blocks/a\\b.liquid": "hi"},
		{"blocks/x%2f.liquid": "hi"}, {"blocks/x.liquid": "\xff"}, {"blocks/x.liquid": "\x00"}, {"blocks/x.liquid": strings.Repeat("x", MaxReleaseFileBytes+1)},
		{"blocks/x.liquid": "hi", "assets/test.js": "hi"}, {"blocks/x.liquid": "hi", "schema/x.json": "{"},
		{"checkout/promo.txt": "<script>"}, {"checkout/promo.txt": "{{ total }}"}, {"checkout/promo.txt": "{% render %}"}, {"checkout/promo.txt": "a\t"}, {"checkout/promo.txt": " "},
		{"checkout/promo.txt": strings.Repeat("x", 2049)},
	} {
		r.Files = files
		if _, err := SignRelease(r, key, false); err == nil {
			t.Error("accepted invalid files")
		}
	}
	r.Files = map[string]string{"checkout/simple.txt": "Hello"}
	if _, err := SignRelease(r, key, false); err != nil {
		t.Fatal(err)
	}
	r.Sequence = 0
	if _, err := SignRelease(r, key, false); err == nil {
		t.Error("zero sequence")
	}
	r.Sequence = 2
	r.Version = "../"
	if _, err := SignRelease(r, key, false); err == nil {
		t.Error("version path")
	}
}

func TestFetchRelease(t *testing.T) {
	r, reg, key := testRelease(t)
	b, err := SignRelease(r, key, false)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "GET" || req.Header.Get("Accept") != "application/json" || req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
			t.Error("unexpected request")
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch req.URL.Path {
		case "/redirect":
			http.Redirect(w, req, "/", http.StatusTemporaryRedirect)
		case "/error":
			w.WriteHeader(http.StatusForbidden)
			w.Write(b)
		case "/html":
			w.Header().Set("Content-Type", "text/html")
			w.Write(b)
		case "/large":
			w.Write(b)
			w.Write([]byte(strings.Repeat(" ", MaxReleaseBytes)))
		default:
			w.Write(b)
		}
	}))
	defer server.Close()
	t.Setenv("MERQA_EXTENSION_DEV_DIR", "")
	reg.URL = server.URL
	if _, err := FetchRelease(t.Context(), reg, id, false); err == nil {
		t.Error("production loopback")
	}
	if got, err := FetchRelease(t.Context(), reg, id, true); err != nil || !reflect.DeepEqual(got, r) {
		t.Fatalf("got %+v %v", got, err)
	}
	for _, p := range []string{"/redirect", "/html", "/large", "/error"} {
		reg.URL = server.URL + p
		if _, err := FetchRelease(t.Context(), reg, id, true); err == nil {
			t.Error(p)
		}
	}
	reg.URL = server.URL
	dir := t.TempDir()
	t.Setenv("MERQA_EXTENSION_DEV_DIR", dir)
	if _, err := FetchRelease(t.Context(), reg, id, true); err == nil {
		t.Error("unexpected network fallback")
	}
	name := filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(id))))
	if err := os.WriteFile(name, b, 0600); err != nil {
		t.Fatal(err)
	}
	reg.URL = server.URL + "/html"
	if _, err := FetchRelease(t.Context(), reg, id, true); err != nil {
		t.Error(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := FetchRelease(ctx, reg, id, true); err == nil {
		t.Error("ignored cancellation")
	}
	if err := os.WriteFile(name, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := FetchRelease(t.Context(), reg, id, true); err == nil {
		t.Error("unverified dev file")
	}
}

func TestReleaseLimits(t *testing.T) {
	r, _, key := testRelease(t)
	r.Files = make(map[string]string)
	for i := 0; i < MaxReleaseFiles; i++ {
		r.Files[fmt.Sprintf("blocks/item-%d.liquid", i)] = "x"
	}
	if _, err := SignRelease(r, key, false); err != nil {
		t.Fatal(err)
	}
	r.Files["blocks/extra.liquid"] = "x"
	if _, err := SignRelease(r, key, false); err == nil {
		t.Error("too many files")
	}
	r.Files = make(map[string]string)
	chunk := strings.Repeat("x", MaxReleaseFileBytes)
	for i := 0; i < MaxReleasePayloadBytes/MaxReleaseFileBytes; i++ {
		r.Files[fmt.Sprintf("blocks/item-%d.liquid", i)] = chunk
	}
	if _, err := SignRelease(r, key, false); err == nil {
		t.Error("JSON framing not included in size limit")
	}
	r.Files["blocks/item-0.liquid"] = "x"
	if _, err := SignRelease(r, key, false); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseDevelopmentBoundary(t *testing.T) {
	r, reg, key := testRelease(t)
	r.AssetURL = "http://localhost:3000/"
	b, err := SignRelease(r, key, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyRelease(b, reg, id, false); err == nil {
		t.Error("local assets accepted in production")
	}
	reg.URL = "http://internal.example.org/latest.json"
	if _, err := VerifyRelease(b, reg, id, true); err == nil {
		t.Error("non-loopback HTTP")
	}
	dir := t.TempDir()
	t.Setenv("MERQA_EXTENSION_DEV_DIR", dir)
	file := filepath.Join(dir, "other.json")
	if err := os.WriteFile(file, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(id))))); err != nil {
		t.Fatal(err)
	}
	reg.URL = "http://localhost:8080/registry"
	if _, err := FetchRelease(t.Context(), reg, id, true); err == nil {
		t.Error("followed development symlink")
	}
}
