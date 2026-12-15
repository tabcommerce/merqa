package integrations

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	provider "tabcommerce.io/platform/klaviyo"
	"testing"
)

type apiTransport func(*http.Request) (*http.Response, error)

func (rt apiTransport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }
func TestKlaviyoKeySealedAndValidated(t *testing.T) {
	s, db, user, store, _ := fixture(t)
	ctx := t.Context()
	client := provider.Client{Transport: apiTransport(func(r *http.Request) (*http.Response, error) {
		code := 200
		if r.Header.Get("Authorization") != "Klaviyo-API-Key pk_good" {
			code = 401
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"test"}]}`))}, nil
	})}
	_, err := s.saveKlaviyo(ctx, user, store, KlaviyoInput{APIKey: "pk_good", Enabled: true}, client)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.saveKlaviyo(ctx, user, store, KlaviyoInput{APIKey: "pk_bad", Enabled: true}, client)
	if err == nil {
		t.Fatal("invalid key accepted")
	}
	var raw []byte
	if err = db.QueryRow(ctx, "SELECT sealed_api_key FROM klaviyo_settings").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	plain, err := s.deps.Sealing.Open(raw)
	if err != nil || string(plain) != "pk_good" || bytes.Contains(raw, plain) {
		t.Fatal("stored credential changed or unsealed")
	}
	got, err := s.klaviyoSettings(ctx, user, store)
	wire, _ := json.Marshal(got)
	if err != nil || !got.Connected || bytes.Contains(wire, plain) || bytes.Contains(wire, []byte("api_key")) {
		t.Fatal("unsafe or missing settings")
	}
}

func TestKlaviyoActivityIncludesPermanentFailure(t *testing.T) {
	s, db, user, store, _ := fixture(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, "INSERT INTO klaviyo_deliveries(event_id,customer_id,kind,payload,status,last_error) VALUES('evt',1,'customer.updated','{}','dead','http_400')"); err != nil {
		t.Fatal(err)
	}
	page, err := s.klaviyoActivity(ctx, user, store, "dead", "")
	if err != nil || len(page.Items) != 1 || page.Items[0].LastError == nil || *page.Items[0].LastError != "http_400" || page.Items[0].NextAttemptAt != nil {
		t.Fatalf("dead delivery missing %+v %v", page, err)
	}
}
