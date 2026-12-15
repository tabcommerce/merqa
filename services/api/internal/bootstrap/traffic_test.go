package bootstrap

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/team"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestOwnAnalyticsAuthorization(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	key, _ := sealedbox.GenerateKey()
	sc := &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.Default(), SealingKey: key, Config: svc.Config{PreviewOrigin: "https://{token}.preview.test"}}
	m := NewModules(sc)
	r := chi.NewRouter()
	r.Use(identity.Middleware(m.Accounts.Resolve, false))
	NewRegistry(sc, m).Register(openapi.NewAPI(r, "development", sc.Logger))
	signup := func() (accounts.User, accounts.Session) {
		t.Helper()
		u, s, e := signUpVerified(ctx, m, db, "Merchant acceptance", uuid.NewString()+"@example.test", "fixture-password-with-length")
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID) })
		return u, s
	}
	owner, ownerSession := signup()
	staff, staffSession := signup()
	store := pgtest.Store(t, db)
	other := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, owner.ID); err != nil {
		t.Fatal(err)
	}
	teams := team.New(team.Deps{DB: db, Now: time.Now})
	invite, err := teams.Invite(ctx, store, owner.ID, staff.Email, team.Assignment{Role: "staff"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = teams.Accept(ctx, staff.ID, invite.Token); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, token, body string, id uuid.UUID) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set(identity.StoreHeader, id.String())
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: token})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	if w := request("GET", "/api/v1/analytics/traffic", ownerSession.Token, "", store); w.Code != 404 {
		t.Fatal("retired route", w.Code)
	}
	path := "/api/v1/analytics/commerce?start=2026-10-01&end=2026-10-07"
	if w := request("GET", path, ownerSession.Token, "", store); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	for _, tc := range []struct {
		role   string
		status int
	}{{"staff", 200}, {"marketer", 200}, {"designer", 403}, {"developer", 403}} {
		var revision int64
		if err := db.QueryRow(ctx, `SELECT revision FROM team_members WHERE user_id=$1`, staff.ID).Scan(&revision); err != nil {
			t.Fatal(err)
		}
		if err := teams.Update(ctx, store, owner.ID, staff.ID, team.Assignment{Role: tc.role}, revision); err != nil {
			t.Fatal(err)
		}
		if w := request("GET", path, staffSession.Token, "", store); w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.role, w.Code, w.Body)
		}
	}
	if w := request("GET", path, ownerSession.Token, "", other); w.Code != 200 {
		t.Fatal("legacy store header changed the authenticated instance", w.Code)
	}
}
