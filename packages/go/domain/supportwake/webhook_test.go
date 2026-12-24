package supportwake

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type stubTransport func(*http.Request) (*http.Response, error)

func (f stubTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func TestWakeProtocol(t *testing.T) {
	key := bytes.Repeat([]byte{13}, 32)
	dst := target{Kind: Dot, URL: "https://example.org/hooks", Secret: "whsec_" + base64.StdEncoding.EncodeToString(key)}
	id, eventID := uuid.New(), uuid.New()
	srv := New(nil, nil)
	var challenge string
	calls := 0
	srv.http.Transport = stubTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		hdr := r.Header
		if r.Method != "POST" || hdr.Get("Authorization") != "" || hdr.Get("X-Mcp-Subscription-Id") != id.String() || hdr.Get("Content-Type") != "application/json" {
			t.Fatal("incorrect webhook headers")
		}
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(hdr.Get("webhook-id") + "." + hdr.Get("webhook-timestamp") + "."))
		mac.Write(data)
		if hdr.Get("webhook-signature") != "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
			t.Fatal("invalid signature")
		}
		var req map[string]any
		if err = json.Unmarshal(data, &req); err != nil {
			t.Fatal(err)
		}
		if calls <= 2 {
			if req["type"] != "verification" || req["challenge"] == "" || req["challenge"] == challenge {
				t.Fatal("missing or reused challenge")
			}
			old := challenge
			challenge = req["challenge"].(string)
			if calls == 2 {
				return reply(200, `{"challenge":"`+old+`"}`), nil
			}
			return reply(200, `{"challenge":"`+challenge+`"}`), nil
		}
		if len(req) != 5 || req["eventId"] != eventID.String() || hdr.Get("webhook-id") != eventID.String() || req["name"] != "support.pending" || req["cursor"] != nil || req["timestamp"] != "2026-12-24T00:00:00Z" {
			t.Fatal("unexpected event")
		}
		payload := req["data"].(map[string]any)
		if len(payload) != 1 || payload["queue"] != "support.pending" {
			t.Fatal("unexpected payload")
		}
		return reply(204, ""), nil
	})
	if !srv.verify(t.Context(), id, dst) || srv.verify(t.Context(), id, dst) {
		t.Fatal("challenge verification")
	}
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	if status := srv.deliver(t.Context(), id, dst, eventID, at); status != 204 {
		t.Fatalf("status %d", status)
	}
	dst.Kind, dst.Secret = Grok, "routine-key"
	srv.http.Transport = stubTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer routine-key" || r.Header.Get("webhook-signature") != "" {
			t.Fatal("bad routine authorization")
		}
		return reply(200, ""), nil
	})
	if status := srv.deliver(t.Context(), id, dst, eventID, at); status != 200 {
		t.Fatal(status)
	}
}

func TestWakeRejectsUnsafeTargets(t *testing.T) {
	for _, u := range []string{"http://example.org", "https://example.org:8443", "https://127.0.0.1", "https://[::1]", "https://example:pwd@example.org", "https://169.254.169.254"} {
		if (target{Kind: Grok, URL: u, Secret: "test"}).valid() {
			t.Fatalf("accepted %q", u)
		}
	}
	for _, secret := range []string{"bad", "whsec_YQ==", "whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 65))} {
		if (target{Kind: Dot, URL: "https://example.org", Secret: secret}).valid() {
			t.Fatal("accepted invalid key")
		}
	}
	if (target{Kind: Grok, URL: "https://example.org", Secret: "key\r\nX:bad"}).valid() {
		t.Fatal("accepted header injection")
	}
	if accepted(Grok, 204) || accepted(Dot, 302) || !accepted(Dot, 202) || !accepted(Grok, 200) {
		t.Fatal("provider acceptance")
	}
}

func TestWakeAppHosts(t *testing.T) {
	manifest := []byte(`{"merqa":{"webhook_hosts":["allowed.example.org"]}}`)
	for _, tc := range []struct {
		kind, raw string
		want      bool
	}{
		{"owner", "https://other.example.org/hook", true},
		{"app", "https://allowed.example.org/hook", true},
		{"app", "https://other.example.org/hook", false},
		{"app", "https://allowed.example.org.attacker.test/hook", false},
		{"app", "http://allowed.example.org/hook", false},
	} {
		if acceptsTarget(tc.kind, manifest, tc.raw) != tc.want {
			t.Errorf("unexpected permission for %v", tc)
		}
	}
}
