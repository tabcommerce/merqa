package externalapps

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func directoryFixture(t *testing.T, f fixture, seq int, life time.Duration, revoked bool) *atomic.Int32 {
	t.Helper()
	now := time.Now().UTC()
	pub, key, _ := ed25519.GenerateKey(nil)
	entries := `[{"client_id":"https://example.com/client","handle":"demo","name":"Demo","publisher":{"name":"Demo","url":"https://example.com"},"category":"tools","summary":{},"listing_url":"https://example.com/demo","icon":{"media_type":"image/webp","data":"UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA"}}]`
	removed := "[]"
	if revoked {
		entries = "[]"
		removed = `["https://example.com/client"]`
	}
	body := []byte(fmt.Sprintf(`{"version":1,"sequence":%d,"issued_at":%q,"expires_at":%q,"entries":%s,"revoked":%s,"themes":[{"id":"7bd39b5e-895d-4c48-b637-e75fff1a57d7","name":"Maison","handle":"maison","release":{"id":"1340eb7a-8f12-4045-89d0-e6af6b38d55c","sequence":2,"version":"2.0","min_schema":45,"package":{"url":"https://example.com/package","size":54321,"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}}]}`, seq, now.Add(-time.Hour).Format(time.RFC3339), now.Add(life).Format(time.RFC3339), entries, removed))
	enc := base64.RawURLEncoding.EncodeToString
	fetch, calls := probe(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/directory" || r.Header.Get("Authorization")+r.Header.Get("Cookie") != "" {
			t.Error("unexpected request")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"payload": enc(body), "signatures": []map[string]string{{"key_id": "test", "alg": "ed25519", "sig": enc(ed25519.Sign(key, body))}}})
	})
	f.WithDirectory("https://example.com/directory")
	f.directory.keys = map[string]ed25519.PublicKey{"test": pub}
	f.directory.client = fetch.client
	return calls
}

func browse(t *testing.T, f fixture) DirectoryData {
	t.Helper()
	data, err := f.BrowseDirectory(t.Context(), f.owner)
	if err != nil || data.Entries == nil {
		t.Fatal(data, err)
	}
	return data
}

func TestDirectoryRejectsRollbackAcrossRestart(t *testing.T) {
	f := setup(t)
	for _, tc := range []struct {
		seq  int
		life time.Duration
		ok   bool
	}{{4, time.Hour, true}, {3, time.Hour, false}, {5, -time.Minute, false}, {4, time.Hour, true}} {
		f.Service = New(f.db, issuer, time.Now)
		directoryFixture(t, f, tc.seq, tc.life, false)
		if browse(t, f).Available != tc.ok {
			t.Fatal(tc)
		}
	}
}

func TestDirectoryFailureDegradesToUnverified(t *testing.T) {
	f := setup(t)
	for _, mode := range []string{"disabled", "no keys", "bad signature", "unreachable"} {
		calls := directoryFixture(t, f, 1, time.Hour, false)
		switch mode {
		case "disabled":
			f.directory.url = ""
		case "no keys":
			f.directory.keys = nil
		case "bad signature":
			f.directory.keys["test"] = make(ed25519.PublicKey, 32)
		case "unreachable":
			f.directory.url = "https://127.0.0.1/catalog"
		}
		if browse(t, f).Available {
			t.Fatal(mode)
		}
		p, err := f.Preview(t.Context(), f.owner, f.request)
		if err != nil || p.Consent == nil || p.Consent.Verified || p.Consent.IconURL != nil {
			t.Fatal(mode, p, err)
		}
		if mode != "bad signature" && calls.Load() != 0 {
			t.Fatal("unexpected DNS lookup", mode)
		}
	}
}

func TestDirectoryIsFetchedOnlyOnDemand(t *testing.T) {
	f := setup(t)
	now := time.Now()
	f.now = func() time.Time { return now }
	calls := directoryFixture(t, f, 1, 2*time.Hour, false)
	if _, err := f.BrowseDirectory(t.Context(), uuid.New()); err == nil {
		t.Fatal("non-owner")
	}
	if l, err := f.Lookup(t.Context(), f.owner, uuid.New(), clientID); err != nil || l.Revoked || l.Verified || calls.Load() != 0 {
		t.Fatal(l, err, calls.Load())
	}
	if !browse(t, f).Available || !browse(t, f).Available || calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	now = now.Add(time.Hour + time.Second)
	if browse(t, f).Available || browse(t, f).Available || calls.Load() != 2 {
		t.Fatal("negative cache", calls.Load())
	}
	now = now.Add(5 * time.Minute)
	if !browse(t, f).Available || calls.Load() != 3 {
		t.Fatal("retry", calls.Load())
	}
}

func TestVerifiedNeedsExactClientID(t *testing.T) {
	f := setup(t)
	now := time.Now()
	f.now = func() time.Time { return now }
	directoryFixture(t, f, 1, time.Minute, false)
	p, err := f.Preview(t.Context(), f.owner, f.request)
	if err != nil || p.Consent == nil || p.Consent.Revoked || !p.Consent.Verified || p.Consent.IconURL == nil {
		t.Fatal(p, err)
	}
	l, err := f.Lookup(t.Context(), f.owner, uuid.New(), clientID)
	if err != nil || l.Revoked || !l.Verified || l.IconURL == nil || *l.IconURL != *p.Consent.IconURL {
		t.Fatal(l, err)
	}
	digest := strings.TrimPrefix(*l.IconURL, "/api/v1/external-apps/directory/icons/")
	if b, err := f.DirectoryIcon(t.Context(), f.owner, digest); err != nil || !strings.HasPrefix(string(b), "\x89PNG") {
		t.Fatal(err)
	}
	for _, id := range []string{clientID + "/", clientID + "2", "https://example.com:443/client"} {
		if f.DirectoryStatus(id).Verified {
			t.Fatal(id)
		}
	}
	now = now.Add(2 * time.Minute)
	if f.DirectoryStatus(clientID).Verified {
		t.Fatal("expired")
	}
}

func TestRevokedInstalledAppIsFlagged(t *testing.T) {
	f := setup(t)
	directoryFixture(t, f, 1, time.Hour, false)
	token := f.issue(t, f.grant(t))
	f.check(t, `SELECT verified AND state='installed' FROM external_apps WHERE id=$1`, token.InstallationID)
	directoryFixture(t, f, 2, time.Hour, true)
	if !browse(t, f).Available {
		t.Fatal("unavailable")
	}
	f.admit(t, token, nil)
	f.check(t, `SELECT verified AND state='installed' FROM external_apps WHERE id=$1`, token.InstallationID)
	s := f.DirectoryStatus(clientID)
	if !s.Revoked || s.Verified || s.IconURL != nil {
		t.Fatal(s)
	}
}

func TestDirectoryRejectsUnsafeResponses(t *testing.T) {
	for _, tc := range []struct {
		code       int
		mime, body string
	}{
		{302, "application/json", "{}"}, {200, "text/html", "{}"}, {200, "application/json", strings.Repeat("x", (2<<20)+1)},
	} {
		f, calls := probe(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://example.com/next")
			w.Header().Set("Content-Type", tc.mime)
			w.WriteHeader(tc.code)
			fmt.Fprint(w, tc.body)
		})
		d := directoryCache{url: "https://example.com/directory", client: f.client}
		if b := d.fetch(t.Context()); len(b) != 0 || calls.Load() != 1 {
			t.Fatal(tc.code, len(b), calls.Load())
		}
	}
}

func TestDirectoryConcurrentRefresh(t *testing.T) {
	f := setup(t)
	calls := directoryFixture(t, f, 1, time.Hour, false)
	done := make(chan bool, 10)
	for range 10 {
		go func() {
			f.refreshDirectory(t.Context())
			done <- f.DirectoryStatus(clientID).Verified
		}()
	}
	for range 10 {
		if !<-done {
			t.Error("missing verified status")
		}
	}
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}

func TestInstalledViewsUseCurrentDirectory(t *testing.T) {
	f := setup(t)
	store := uuid.New()
	token := f.issue(t, f.grant(t))
	now := time.Now()
	f.now = func() time.Time { return now }
	check := func(verified, revoked bool, icon *string) {
		t.Helper()
		list, err := f.List(t.Context(), f.owner, store)
		if err != nil || len(list) != 1 {
			t.Fatalf("list: %v, count %d", err, len(list))
		}
		detail, err := f.Detail(t.Context(), f.owner, store, token.InstallationID)
		if err != nil {
			t.Fatal(err)
		}
		for view, app := range map[string]ExternalApp{"list": list[0], "detail": detail.ExternalApp} {
			if app.ID != token.InstallationID || app.Verified != verified || app.Revoked != revoked || (app.IconURL == nil) != (icon == nil) || icon != nil && *app.IconURL != *icon {
				t.Errorf("%s verified=%t revoked=%t icon=%v", view, app.Verified, app.Revoked, app.IconURL)
			}
		}
	}
	calls := directoryFixture(t, f, 1, time.Hour, false)
	if _, err := f.List(t.Context(), uuid.New(), store); err == nil {
		t.Fatal("non-owner list")
	}
	if _, err := f.Detail(t.Context(), uuid.New(), store, token.InstallationID); err == nil {
		t.Fatal("non-owner detail")
	}
	if calls.Load() != 0 {
		t.Fatal("unauthorized directory fetch")
	}
	list, err := f.List(t.Context(), f.owner, store)
	if err != nil || len(list) != 1 || !list[0].Verified || list[0].IconURL == nil || calls.Load() != 1 {
		t.Fatalf("cold list: %+v err=%v requests=%d", list, err, calls.Load())
	}
	check(true, false, list[0].IconURL)
	if calls.Load() != 1 {
		t.Fatal("cached views refreshed the directory")
	}

	calls = directoryFixture(t, f, 2, time.Minute, true)
	detail, err := f.Detail(t.Context(), f.owner, store, token.InstallationID)
	if err != nil || !detail.Revoked || calls.Load() != 1 {
		t.Fatalf("cold detail: %+v err=%v requests=%d", detail, err, calls.Load())
	}
	check(false, true, nil)
	now = now.Add(2 * time.Minute)
	// A3's probe returns a private address on the second lookup. Both views
	// still return the installed app and share the five-minute failure cache.
	check(false, false, nil)
	if calls.Load() != 2 {
		t.Fatal("expired views failed to coalesce retry", calls.Load())
	}
	now = now.Add(5 * time.Minute)
	detail, err = f.Detail(t.Context(), f.owner, store, token.InstallationID)
	if err != nil || !detail.Revoked || calls.Load() != 3 {
		t.Fatal("detail did not recover", err, calls.Load())
	}
}

func TestSharedRefreshSurvivesCallerCancellation(t *testing.T) {
	f := setup(t)
	calls := directoryFixture(t, f, 1, time.Hour, false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.refreshDirectory(ctx)
	f.refreshDirectory(t.Context())
	if !f.DirectoryStatus(clientID).Verified || calls.Load() != 1 {
		t.Fatal("caller cancellation poisoned shared directory")
	}
}

func TestRevokedBeforeConsentStillAllowsInstall(t *testing.T) {
	f := setup(t)
	calls := directoryFixture(t, f, 1, time.Hour, true)
	preview, err := f.Preview(t.Context(), f.owner, f.request)
	if err != nil || preview.Consent == nil {
		t.Fatal(preview, err)
	}
	lookup, err := f.Lookup(t.Context(), f.owner, uuid.New(), clientID)
	if err != nil || lookup.InstallationID != nil || calls.Load() != 1 {
		t.Fatal(lookup, err, calls.Load())
	}
	for _, view := range []AppIdentity{preview.Consent.AppIdentity, lookup.AppIdentity} {
		if !view.Revoked || view.Verified || view.IconURL != nil {
			t.Errorf("missing revoked warning: %+v", view)
		}
	}
	token := f.issue(t, f.grant(t))
	f.check(t, `SELECT NOT verified AND state='installed' FROM external_apps WHERE id=$1`, token.InstallationID)
}

func TestDirectoryRefreshReleasesWaitersOnPanic(t *testing.T) {
	s := New(nil, issuer, time.Now).WithDirectory("https://example.com/directory")
	d := s.directory
	d.keys["test"] = make([]byte, ed25519.PublicKeySize)
	var waiting chan struct{}
	d.client.Transport = tripFunc(func(*http.Request) (*http.Response, error) {
		waiting = d.loading
		panic("fetch failed")
	})
	func() {
		defer func() {
			if recover() != "fetch failed" {
				t.Fatal("expected fetch panic")
			}
		}()
		s.refreshDirectory(t.Context())
	}()
	select {
	case <-waiting:
	default:
		t.Fatal("waiters still blocked")
	}
	if d.loading != nil {
		t.Fatal("refresh still marked in progress")
	}
	var calls countTrips
	d.client.Transport = &calls
	s.refreshDirectory(t.Context())
	if calls != 1 {
		t.Fatal("next request did not retry")
	}
}

func TestThemeDirectorySharesAppCacheAndSequence(t *testing.T) {
	f := setup(t)
	calls := directoryFixture(t, f, 4, time.Hour, false)
	if !browse(t, f).Available {
		t.Fatal("missing apps")
	}
	seq, items, ok := f.ThemeDirectory(t.Context())
	if !ok || seq != 4 || len(items) != 1 || items[0].Handle != "maison" || calls.Load() != 1 {
		t.Fatal(seq, items, ok, calls.Load())
	}
	directoryFixture(t, f, 3, time.Hour, false)
	if _, _, ok = f.ThemeDirectory(t.Context()); ok {
		t.Fatal("theme directory accepted rollback")
	}
}

func TestDirectorySwitchKeepsSequenceAndClearsBadges(t *testing.T) {
	f := setup(t)
	directoryFixture(t, f, 7, time.Hour, false)
	if data := browse(t, f); !data.Available || len(data.Entries) != 1 || !f.DirectoryStatus(clientID).Verified {
		t.Fatal("expected trusted entry")
	}
	f.WithDirectory("")
	if browse(t, f).Available || f.DirectoryStatus(clientID).Verified {
		t.Fatal("disabled source retained badge")
	}
	directoryFixture(t, f, 6, time.Hour, false)
	f.directory.url = "https://example.com/directory?mirror=2"
	if browse(t, f).Available {
		t.Fatal("source switch reset sequence")
	}
	directoryFixture(t, f, 8, time.Hour, true)
	if data := browse(t, f); !data.Available || len(data.Entries) != 0 || f.DirectoryStatus(clientID).Verified {
		t.Fatal("signed empty list indistinguishable from failure")
	}
	directoryFixture(t, f, 9, time.Hour, false)
	if !browse(t, f).Available || !f.DirectoryStatus(clientID).Verified {
		t.Fatal("source did not recover")
	}
}
