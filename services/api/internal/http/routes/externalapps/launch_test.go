package externalapps

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/routes/oauth"
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/externalapps"
	"tabcommerce.io/platform/clientip"
)

func TestLaunchExternalApp(t *testing.T) {
	f := fixture(t)
	path, tokenID := f.seedApp(t, "login")
	const login = "private-owner-login"
	const client = "https://example.com/app.json"
	s := module.New(f.db, "https://admin.test", nil)
	access := "mq_at_" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	tokenHash, loginHash := sha256.Sum256([]byte(access)), sha256.Sum256([]byte(login))
	f.exec(t, `UPDATE integration_tokens SET token_hash=$2 WHERE id=$1`, tokenID, tokenHash[:])
	f.exec(t, `INSERT INTO sessions(token_hash,user_id,expires_at) VALUES($1,$2,now()+interval '1 hour')`, loginHash[:], f.owner)
	r := chi.NewRouter()
	r.Use(identity.Middleware(func(_ context.Context, cookie string, _ uuid.UUID) (accounts.Access, error) {
		a := accounts.Access{StoreID: f.store, UserID: f.owner, Role: "owner"}
		if cookie != login {
			a.Role = "staff"
		}
		return a, nil
	}, false))
	NewHandler(s).RegisterLaunch(humachi.New(r, huma.DefaultConfig("test", "1")))
	nonce := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	launch := func(cookie string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/external-apps"+path+"/launch", strings.NewReader(`{"expected_revision":1,"nonce":"`+nonce+`"}`))
		req.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: cookie})
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want || strings.Contains(w.Body.String(), access) || strings.Contains(w.Body.String(), login) {
			t.Fatalf("launch status %d, want %d", w.Code, want)
		}
		return w
	}
	launch("", 401)
	launch("employee", 403)
	launch(login, 409)
	metadata := []byte(`{"client_id":"https://example.com/app.json","client_name":"Demo","scope":"orders.read","redirect_uris":["https://example.com/cb"],"merqa":{"manifest_version":1,"embed":{"url":"https://example.com/inside","protocol":1}}}`)
	f.exec(t, `UPDATE external_apps SET client_id=$2,metadata=$3 WHERE token_id=$1`, tokenID, client, metadata)
	var out struct {
		Data module.AppLaunch `json:"data"`
	}
	if err := json.Unmarshal([]byte(success(t, launch(login, 200))), &out); err != nil || out.Data.URL != "https://example.com/inside" || out.Data.Ticket == "" {
		t.Fatal("incomplete launch", err)
	}
	h := oauth.AppSessionHandler(s, clientip.Resolver{})
	request := func(action, credential string, want int) module.AppSessionResponse {
		t.Helper()
		body := url.Values{"action": {action}, "credential": {credential}, "nonce": {nonce}, "client_id": {client}}
		req := httptest.NewRequest("POST", oauth.AppSessionPath, strings.NewReader(body.Encode()))
		req.Header.Set("Authorization", "Bearer "+access)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), access) || strings.Contains(w.Body.String(), login) || strings.Contains(w.Body.String(), credential) {
			t.Fatalf("%s %d, want %d", action, w.Code, want)
		}
		var response module.AppSessionResponse
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.UserID != f.owner {
				t.Fatal("app login failed", err)
			}
		}
		return response
	}
	session := request("exchange", out.Data.Ticket, 200)
	request("exchange", out.Data.Ticket, 400)
	request("introspect", session.SessionToken, 200)
	f.exec(t, `DELETE FROM sessions WHERE token_hash=$1`, loginHash[:])
	request("introspect", session.SessionToken, 400)
}
