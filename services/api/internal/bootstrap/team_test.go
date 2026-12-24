package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/team"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
)

func TestTeamAuthorization(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	sc := &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.Default(), Config: svc.Config{PreviewOrigin: "https://{token}.preview.test"}}
	m := NewModules(sc)
	r := chi.NewRouter()
	r.Use(identity.Middleware(m.Accounts.Resolve, false))
	api := openapi.NewAPI(r, "development", sc.Logger)
	NewRegistry(sc, m).Register(api)
	signUp := func() (accounts.User, accounts.Session) {
		t.Helper()
		u, s, err := signUpVerified(ctx, m, db, "Team test", uuid.NewString()+"@example.test", "test-password-with-length")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID) })
		return u, s
	}
	owner, ownerSession := signUp()
	staff, staffSession := signUp()
	store := pgtest.Store(t, db)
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
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set(identity.StoreHeader, store.String())
		if token != "" {
			req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: token})
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	t.Run("support owner settings", func(t *testing.T) {
		for _, path := range []string{"/api/v1/support/duty", "/api/v1/support/capacity"} {
			for _, tc := range []struct {
				token string
				want  int
			}{{"", 401}, {staffSession.Token, 403}, {ownerSession.Token, 200}} {
				if w := request("GET", path, tc.token, ""); w.Code != tc.want {
					t.Errorf("%s got %d want %d", path, w.Code, tc.want)
				}
			}
		}
	})
	t.Run("purchase permissions", func(t *testing.T) {
		const path = "/api/v1/purchases"
		const enable = `{"enrolling":true,"charging":true,"notices":true,"extensions":false}`
		const stop = `{"enrolling":false,"charging":false,"notices":false,"extensions":false}`
		for _, tc := range []struct {
			method, route, session, body string
			code                         int
		}{
			{"GET", path, "", "", 401},
			{"GET", path, staffSession.Token, "", 200},
			{"GET", path + "/readiness", staffSession.Token, "", 403},
			{"GET", path + "/readiness", ownerSession.Token, "", 200},
			{"PUT", path + "/settings", staffSession.Token, enable, 403},
			{"PUT", path + "/settings", ownerSession.Token, enable, 409},
			{"PUT", path + "/settings", ownerSession.Token, stop, 200},
		} {
			w := request(tc.method, tc.route, tc.session, tc.body)
			if w.Code != tc.code {
				t.Errorf("%s %s: got %d, expected %d: %.180s", tc.method, tc.route, w.Code, tc.code, w.Body.String())
			}
		}
	})
	if w := request("GET", "/api/v1/team", "", ""); w.Code != 401 {
		t.Fatalf("team authentication: %d %s", w.Code, w.Body.String())
	}
	if w := request("GET", "/api/v1/team", ownerSession.Token, ""); w.Code != 200 {
		t.Fatalf("owner team: %d %s", w.Code, w.Body.String())
	}
	if w := request("GET", "/api/v1/team/access", staffSession.Token, ""); w.Code != 200 {
		t.Fatalf("employee access: %d %s", w.Code, w.Body.String())
	}
	for _, c := range [][2]string{{"GET", "/api/v1/team"}, {"GET", "/api/v1/store"}, {"GET", "/api/v1/notifications/order-email-deliverability"}, {"POST", "/api/v1/orders/12/refunds"}, {"DELETE", "/api/v1/products/12"}, {"GET", "/api/v1/markets"}} {
		if w := request(c[0], c[1], staffSession.Token, ""); w.Code != 403 {
			t.Errorf("staff %s %s = %d: %s", c[0], c[1], w.Code, w.Body.String())
		}
	}
	revision := func() int64 {
		t.Helper()
		var v int64
		if err := db.QueryRow(ctx, `SELECT revision FROM team_members WHERE user_id=$1`, staff.ID).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if err = teams.Update(ctx, store, owner.ID, staff.ID, team.Assignment{Role: "staff", Grants: []string{"orders.refund", "products.delete"}}, revision()); err != nil {
		t.Fatal(err)
	}
	if w := request("GET", "/api/v1/team/access", staffSession.Token, ""); !bytes.Contains(w.Body.Bytes(), []byte("orders.refund")) {
		t.Fatal("updated grants not reflected", w.Body.String())
	}
	if err = teams.Update(ctx, store, owner.ID, staff.ID, team.Assignment{Role: "marketer"}, revision()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/orders", "/api/v1/customers"} {
		if w := request("GET", path, staffSession.Token, ""); w.Code != 403 {
			t.Errorf("marketer PII %s: %d", path, w.Code)
		}
	}
	// Without orders.write a member cannot mark a payment situation handled (payment-attention.md).
	if w := request("POST", "/api/v1/orders/12/payment-attention/3f9c0a1b2c4d/handle", staffSession.Token, ""); w.Code != 403 {
		t.Errorf("marketer payment attention handle: %d %s", w.Code, w.Body.String())
	}
	if err = teams.Remove(ctx, store, owner.ID, staff.ID, revision()); err != nil {
		t.Fatal(err)
	}
	if w := request("GET", "/api/v1/team/access", staffSession.Token, ""); w.Code != 403 {
		t.Fatal("removed user retained access", w.Code)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
		} `json:"paths"`
	}
	raw, _ := GenerateOpenAPIJSON()
	if err = json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	for _, methods := range spec.Paths {
		for _, op := range methods {
			if op.OperationID == "" {
				continue
			}
			permission, known := team.Required(op.OperationID, "pages", "product")
			if !known {
				t.Errorf("operation needs explicit permission: %s", op.OperationID)
			} else if (permission != "") != (routes.OperationAccess(op.OperationID) == routes.RequireStore) {
				t.Errorf("%s: permission %q disagrees with route access %v", op.OperationID, permission, routes.OperationAccess(op.OperationID))
			}
		}
	}
}

func TestTeamSuspensionRoutes(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	sc := &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.Default(), Config: svc.Config{PreviewOrigin: "https://{token}.preview.test"}}
	m := NewModules(sc)
	r := chi.NewRouter()
	r.Use(identity.Middleware(m.Accounts.Resolve, false))
	NewRegistry(sc, m).Register(openapi.NewAPI(r, "development", sc.Logger))
	signUp := func() (accounts.User, accounts.Session) {
		t.Helper()
		u, s, err := signUpVerified(ctx, m, db, "Team test", uuid.NewString()+"@example.test", "test-password-with-length")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID) })
		return u, s
	}
	owner, ownerSession := signUp()
	coOwner, coOwnerSession := signUp()
	staff, staffSession := signUp()
	store := pgtest.Store(t, db)
	for _, u := range []uuid.UUID{owner.ID, coOwner.ID} {
		if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, u); err != nil {
			t.Fatal(err)
		}
	}
	teams := team.New(team.Deps{DB: db, Now: time.Now})
	invite, err := teams.Invite(ctx, store, owner.ID, staff.Email, team.Assignment{Role: "staff"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = teams.Accept(ctx, staff.ID, invite.Token); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set(identity.StoreHeader, store.String())
		req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: token})
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	type rosterMember struct {
		UserID   uuid.UUID `json:"user_id"`
		Status   string    `json:"status"`
		Revision int64     `json:"revision"`
	}
	member := func(id uuid.UUID) rosterMember {
		t.Helper()
		w := request("GET", "/api/v1/team", ownerSession.Token, "")
		var out struct {
			Data struct {
				Members []rosterMember `json:"members"`
			} `json:"data"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("roster: %d %s", w.Code, w.Body.String())
		}
		for _, m := range out.Data.Members {
			if m.UserID == id {
				return m
			}
		}
		t.Fatalf("member %s missing", id)
		return rosterMember{}
	}
	act := func(action string, id uuid.UUID, revision int64, token string) *httptest.ResponseRecorder {
		t.Helper()
		method, path := "POST", "/api/v1/team/members/"+id.String()+"/"+action
		if action == "remove" {
			method, path = "DELETE", "/api/v1/team/members/"+id.String()
		}
		return request(method, path, token, fmt.Sprintf(`{"expected_revision":%d}`, revision))
	}
	expect := func(w *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		if w.Code != status || (code != "" && !bytes.Contains(w.Body.Bytes(), []byte(`"`+code+`"`))) {
			t.Fatalf("want %d %s, got %d %s", status, code, w.Code, w.Body.String())
		}
	}
	inList := func(token string) bool {
		t.Helper()
		w := request("GET", "/api/v1/stores", token, "")
		if w.Code != 200 {
			t.Fatalf("stores: %d %s", w.Code, w.Body.String())
		}
		return bytes.Contains(w.Body.Bytes(), []byte(store.String()))
	}

	// Employee: suspended → no access on the next request; reactivated → back.
	staffRevision := member(staff.ID).Revision
	expect(act("suspend", staff.ID, staffRevision, ownerSession.Token), 200, "")
	if got := member(staff.ID); got.Status != "suspended" {
		t.Fatalf("roster status %+v", got)
	}
	expect(request("GET", "/api/v1/team/access", staffSession.Token, ""), 403, "")
	if inList(staffSession.Token) {
		t.Fatal("suspended employee still lists the store")
	}
	expect(act("reactivate", staff.ID, staffRevision, ownerSession.Token), 409, "team_changed")
	expect(act("reactivate", staff.ID, member(staff.ID).Revision, ownerSession.Token), 200, "")
	expect(request("GET", "/api/v1/team/access", staffSession.Token, ""), 200, "")

	// Owner: suspended → every owner check refuses.
	expect(act("suspend", coOwner.ID, member(coOwner.ID).Revision, ownerSession.Token), 200, "")
	expect(request("GET", "/api/v1/team/access", coOwnerSession.Token, ""), 403, "")
	expect(request("GET", "/api/v1/team", coOwnerSession.Token, ""), 403, "")
	if inList(coOwnerSession.Token) {
		t.Fatal("suspended owner still lists the store")
	}
	q := sqlc.New(db)
	if dev, err := q.DeveloperOwner(ctx, coOwner.ID); err != nil || dev.Owner {
		t.Fatalf("developer owner check: %+v %v", dev, err)
	}
	if in, err := q.IntegrationOwner(ctx, coOwner.ID); err != nil || in.Owner {
		t.Fatalf("integration owner check: %+v %v", in, err)
	}

	// Guards: the last active owner and the actor themselves.
	expect(act("suspend", owner.ID, member(owner.ID).Revision, ownerSession.Token), 409, "last_owner")
	expect(act("remove", owner.ID, member(owner.ID).Revision, ownerSession.Token), 409, "last_owner")
	expect(act("reactivate", coOwner.ID, member(coOwner.ID).Revision, ownerSession.Token), 200, "")
	expect(request("GET", "/api/v1/team/access", coOwnerSession.Token, ""), 200, "")
	if !inList(coOwnerSession.Token) {
		t.Fatal("reactivated owner lost the store")
	}
	expect(act("suspend", owner.ID, member(owner.ID).Revision, ownerSession.Token), 422, "team_self")
	expect(act("remove", owner.ID, member(owner.ID).Revision, ownerSession.Token), 422, "team_self")
	expect(act("remove", coOwner.ID, 1, ownerSession.Token), 409, "team_changed")
	expect(act("suspend", owner.ID, member(owner.ID).Revision, staffSession.Token), 403, "")
	expect(act("remove", coOwner.ID, member(coOwner.ID).Revision, ownerSession.Token), 200, "")
	expect(request("GET", "/api/v1/team/access", coOwnerSession.Token, ""), 403, "")
}

// Marketer and designer translate (team.md): the workbench reads the market languages before anything
// else, so translators read market settings without being able to change them.
func TestTranslatorsReadMarketLanguages(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	sc := &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.Default(), Config: svc.Config{PreviewOrigin: "https://{token}.preview.test"}}
	m := NewModules(sc)
	r := chi.NewRouter()
	r.Use(identity.Middleware(m.Accounts.Resolve, false))
	NewRegistry(sc, m).Register(openapi.NewAPI(r, "development", sc.Logger))
	signUp := func() (accounts.User, accounts.Session) {
		t.Helper()
		u, s, err := signUpVerified(ctx, m, db, "Translator test", uuid.NewString()+"@example.test", "test-password-with-length")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID) })
		return u, s
	}
	owner, _ := signUp()
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, owner.ID); err != nil {
		t.Fatal(err)
	}
	teams := team.New(team.Deps{DB: db, Now: time.Now})
	for _, role := range []string{"marketer", "designer", "staff"} {
		member, session := signUp()
		invite, err := teams.Invite(ctx, store, owner.ID, member.Email, team.Assignment{Role: role})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = teams.Accept(ctx, member.ID, invite.Token); err != nil {
			t.Fatal(err)
		}
		status := func(method, path, body string) int {
			t.Helper()
			req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
			req.Header.Set(identity.StoreHeader, store.String())
			req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: session.Token})
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			return w.Code
		}
		// The test store has no Woo connection, so an authorized read fails later, in the Bridge call; only 403 is the policy.
		read := status("GET", "/api/v1/markets", "")
		if translator := role != "staff"; translator != (read != http.StatusForbidden) {
			t.Errorf("%s GET /api/v1/markets = %d; translators read market languages, other roles without markets.read do not", role, read)
		}
		wantReadiness := http.StatusOK
		if role == "staff" {
			wantReadiness = http.StatusForbidden
		}
		if code := status("GET", "/api/v1/markets/readiness", ""); code != wantReadiness {
			t.Errorf("%s GET /api/v1/markets/readiness = %d, want %d", role, code, wantReadiness)
		}
		if code := status("PUT", "/api/v1/markets", `{"expected_version":"v","markets":[]}`); code != http.StatusForbidden {
			t.Errorf("%s PUT /api/v1/markets = %d; reading the languages must not allow changing markets", role, code)
		}
	}
}
