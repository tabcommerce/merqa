package oauth

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/api/internal/modules/externalapps"
	"tabcommerce.io/platform/clientip"
	"tabcommerce.io/platform/pgtest"
)

var validRefresh = "grant_type=refresh_token&client_id=https://example.com/client&refresh_token=mq_rt_" + strings.Repeat("a", 64)

func TestTokenEndpointLimitsBeforeDatabase(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	now := time.Now()
	h := TokenHandler(externalapps.New(db, "https://admin.test", func() time.Time { return now }), clientip.Resolver{})
	call := func(source int, body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", TokenPath, strings.NewReader(body))
		r.RemoteAddr = fmt.Sprintf("192.0.2.%d:3456", source)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Forwarded-For", "203.0.113.9")
		before := db.Stat().AcquireCount()
		w := httptest.NewRecorder()
		h(w, r)
		queried := db.Stat().AcquireCount() > before
		if w.Code != want || want == 429 && w.Header().Get("Retry-After") == "" || queried != (want == 400 && body == validRefresh) {
			t.Fatalf("status %d, database %v", w.Code, queried)
		}
	}
	for _, bad := range []string{"", validRefresh + "&scope=", validRefresh + "&client_id=x", validRefresh + "a", validRefresh + "&client_secret=x", validRefresh + "&code=", strings.Replace(validRefresh, "mq_rt_", "mq_at_", 1), strings.Replace(validRefresh, "https", "http", 1), "grant_type=authorization_code&client_id=https://example.org/doc&code=123&redirect_uri=x&code_verifier=no", strings.Repeat("x", 130<<10)} {
		call(1, bad, 400)
	}
	for source := 1; source <= 4; source++ {
		for range 30 {
			call(source, validRefresh, 400)
		}
		call(source, validRefresh, 429)
	}
	call(5, validRefresh, 429)
	now = now.Add(time.Minute)
	call(1, validRefresh, 400)
}

func TestTokenEndpointShape(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	h := TokenHandler(externalapps.New(db, "https://admin.test", time.Now), clientip.Resolver{})
	for _, tc := range []struct{ path, content, auth, want string }{
		{TokenPath, "application/x-www-form-urlencoded; charset=UTF-8", "", "invalid_grant"},
		{TokenPath + "?code=secret", "application/x-www-form-urlencoded", "", "invalid_request"},
		{TokenPath, "application/json", "", "invalid_request"},
		{TokenPath, "application/x-www-form-urlencoded", "Basic x", "invalid_request"},
	} {
		r := httptest.NewRequest("POST", tc.path, strings.NewReader(validRefresh))
		r.Header.Set("Content-Type", tc.content)
		r.Header.Set("Authorization", tc.auth)
		r.Header.Set("Origin", "https://other.example")
		r.Header.Set("Cookie", "secret=value")
		w := httptest.NewRecorder()
		h(w, r)
		var out map[string]string
		if w.Code != 400 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Set-Cookie") != "" || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out) != 2 || out["error"] != tc.want || out["error_description"] == "" {
			t.Fatal(w.Code, tc.want)
		}
	}
}
