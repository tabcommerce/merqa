package resend

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }
func TestAccountEmailBoundary(t *testing.T) {
	calls := 0
	c := New("re_fixture", "Merqa <accounts@example.test>", &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://api.resend.com/emails" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer re_fixture" || r.Header.Get("Idempotency-Key") != "account-reset/unique" {
			t.Fatal("invalid request boundary")
		}
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		if in["from"] != "Merqa <accounts@example.test>" || !strings.Contains(in["html"].(string), ">042137<") || in["to"].([]any)[0] != "owner@example.test" {
			t.Fatal("mail incomplete")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"accepted-email"}`))}, nil
	})})
	if e := c.SendAccountCode(context.Background(), "owner@example.test", "reset", "042137", "account-reset/unique"); e != nil || calls != 1 {
		t.Fatal(e, calls)
	}
	if e := c.SendAccountCode(context.Background(), "owner@example.test", "invented", "042137", "account-reset/unique"); e == nil || calls != 1 {
		t.Fatal("unknown purpose sent")
	}
}
