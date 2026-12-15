package bootstrap

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/externalapps"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type tokenTrace struct{ bytes.Buffer }

func (b *tokenTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	fmt.Fprintln(b, d.SQL)
	for _, arg := range d.Args {
		if raw, ok := arg.([]byte); ok {
			b.Write(raw)
		} else {
			fmt.Fprint(b, arg)
		}
	}
	return ctx
}

func (b *tokenTrace) TraceQueryEnd(_ context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	fmt.Fprintln(b, d.Err)
}

func TestTokenLeakSentinels(t *testing.T) {
	ctx := t.Context()
	cfg := pgtest.PristinePool(t).Config()
	var trace tokenTrace
	cfg.ConnConfig.Tracer = &trace
	db, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	var logs bytes.Buffer
	key, _ := sealedbox.GenerateKey()
	const origin = "https://admin.test"
	f := storeFixtureWithServiceContext(t, &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.New(slog.NewJSONHandler(&logs, nil)), SealingKey: key, StorefrontPublicKey: key.Public(), Config: svc.Config{Environment: "development", PreviewOrigin: "https://{token}.preview.test", AdminOrigin: origin}})
	code := strings.Repeat("C", 42) + "A"
	verifier := strings.Repeat("Verifier", 8)
	hash := sha256.Sum256([]byte(code))
	pkce := sha256.Sum256([]byte(verifier))
	_, e = db.Exec(ctx, `INSERT INTO external_app_codes(code_hash,client_id,redirect_uri,code_challenge,scopes,consented_by,metadata,manifest_digest,expires_at)
 SELECT $1,'https://example.org/app','https://example.org/cb',$2,'{products.read}',user_id,'{"client_id":"https://example.org/app","client_name":"Example"}',sha256('manifest'),now()+interval '5 minutes' FROM memberships WHERE role='owner'`, hash[:], base64.RawURLEncoding.EncodeToString(pkce[:]))
	if e != nil {
		t.Fatal(e)
	}
	trace.Reset()
	post := func(form url.Values, status int) externalapps.TokenResponse {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/oauth/token", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "https://app.test")
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		r.Header.Set("Cookie", "merqa=sentinel")
		w := httptest.NewRecorder()
		f.router.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Set-Cookie") != "" {
			t.Fatal(w.Code)
		}
		var p externalapps.TokenResponse
		if status == 200 {
			if json.Unmarshal(w.Body.Bytes(), &p) != nil || p.TokenType != "Bearer" || p.ExpiresIn != 3600 || p.StoreID != f.store || p.InstallationID.String() == "00000000-0000-0000-0000-000000000000" || p.APIBase != origin+"/api/public/v1" || p.Scope != "products.read" || p.AccessToken == "" || p.RefreshToken == "" {
				t.Fatal("token response")
			}
		} else {
			logs.Write(w.Body.Bytes())
			if !strings.Contains(w.Body.String(), "invalid_grant") {
				t.Fatal("missing invalid_grant")
			}
		}
		return p
	}
	grant := url.Values{"grant_type": {"authorization_code"}, "client_id": {"https://example.org/app"}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {"https://example.org/cb"}}
	p := post(grant, 200)
	refresh := url.Values{"client_id": grant["client_id"], "grant_type": {"refresh_token"}, "refresh_token": {p.RefreshToken}}
	q := post(refresh, 200)
	post(grant, 400)
	post(refresh, 400)
	r := httptest.NewRequest("GET", "/api/public/v1/identity", nil)
	r.Header.Set("Authorization", "Bearer "+q.AccessToken)
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, r)
	if w.Code != 401 || !strings.Contains(w.Body.String(), "invalid_credential") {
		t.Fatal(w.Code)
	}
	logs.Write(w.Body.Bytes())
	var audit string
	if err := db.QueryRow(ctx, `SELECT json_agg(a)::text FROM audit_events a`).Scan(&audit); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(audit, "authorization_code_replay") || !strings.Contains(logs.String(), "/api/oauth/token") || !strings.Contains(trace.String(), "external_app_codes") {
		t.Fatal("missing evidence")
	}
	for _, secret := range []string{code, verifier, p.AccessToken, p.RefreshToken, q.AccessToken, q.RefreshToken} {
		if strings.Contains(logs.String()+trace.String()+audit, secret) {
			t.Fatal("secret leaked")
		}
	}
}
