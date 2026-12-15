package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/api/internal/modules/externalapps"
	"tabcommerce.io/platform/clientip"
	"tabcommerce.io/platform/pgtest"
)

func TestRevocationEndpointUninstallsAndRetainsData(t *testing.T) {
	for _, access := range []bool{false, true} {
		db := pgtest.IsolatedPool(t)
		pgtest.Store(t, db)
		ctx := t.Context()
		s := externalapps.New(db, "https://admin.test", time.Now)
		h := RevokeHandler(s, clientip.Resolver{})
		at := "mq_at_" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
		rt := "mq_rt_" + strings.Repeat("x", 64)
		client := "https://example.org/app"
		ah, rh := sha256.Sum256([]byte(at)), sha256.Sum256([]byte(rt))
		_, e := db.Exec(ctx, `WITH parent AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',$1,'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id)
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash)
 SELECT $2,'demo','{}',sha256('{}'),'{products.read}',id,sha256('family'),$3 FROM parent`, ah[:], client, rh[:])
		if e != nil {
			t.Fatal(e)
		}
		call := func(id, token string, want int, extra bool) {
			t.Helper()
			v := url.Values{"client_id": {id}, "token": {token}}
			if extra {
				v.Set("data", "delete")
			}
			before := db.Stat().AcquireCount()
			r := httptest.NewRequest("POST", RevokePath, strings.NewReader(v.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", "https://example.org")
			r.Header.Set("Cookie", "example=secret")
			w := httptest.NewRecorder()
			h(w, r)
			if w.Code != want || w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), token) {
				t.Fatal("unexpected response", w.Code)
			}
			if want != 200 && before != db.Stat().AcquireCount() {
				t.Fatal("invalid request reached the store")
			}
		}
		call(client, "malformed", 400, false)
		call(client, rt, 400, true)
		call(client+"/other", at, 200, false)
		call(client, "mq_rt_"+strings.Repeat("a", 64), 200, false)
		var ok bool
		if err := db.QueryRow(ctx, `SELECT state='installed' FROM external_apps`).Scan(&ok); err != nil || !ok {
			t.Fatal(err)
		}
		if access {
			call(client, at, 200, false)
		} else {
			call(client, rt, 200, false)
		}
		call(client, rt, 200, false)
		if err := db.QueryRow(ctx, `SELECT state='uninstalled' AND purge_at=uninstalled_at+interval '30 days' AND refresh_hash IS NULL AND (SELECT count(*) FROM audit_events WHERE action='external_app.uninstall')=1 FROM external_apps`).Scan(&ok); err != nil || !ok {
			t.Fatal(err)
		}
		for range 26 {
			if s.OAuthRetryAfter("192.0.2.1") != 0 {
				t.Fatal("unexpected rate")
			}
		}
		call(client, at, 429, false)
	}
}
