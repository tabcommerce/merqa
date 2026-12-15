package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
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
)

// Custom roles through the real router: DTO validation, error mapping, the
// owner-only boundary and per-request enforcement of a custom role's selection.
func TestTeamCustomRoleRoutes(t *testing.T) {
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
	support, supportSession := signUp()
	staff, staffSession := signUp()
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, owner.ID); err != nil {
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
	type role struct {
		ID          *uuid.UUID `json:"id"`
		Key         string     `json:"key"`
		Name        string     `json:"name"`
		Description string     `json:"description"`
		Builtin     bool       `json:"builtin"`
		Permissions []string   `json:"permissions"`
		Revision    int64      `json:"revision"`
		Members     int64      `json:"members"`
		Invitations int64      `json:"invitations"`
	}
	decode := func(w *httptest.ResponseRecorder, into any) {
		t.Helper()
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil || json.Unmarshal(envelope.Data, into) != nil {
			t.Fatalf("response %d: %s", w.Code, w.Body.String())
		}
	}
	errorCode := func(w *httptest.ResponseRecorder) string {
		var envelope struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &envelope)
		return envelope.Error.Code
	}
	expect := func(w *httptest.ResponseRecorder, status int, code, what string) {
		t.Helper()
		if w.Code != status || (code != "" && errorCode(w) != code) {
			t.Fatalf("%s: %d %s, want %d %s", what, w.Code, w.Body.String(), status, code)
		}
	}

	// The owner reads the catalogue and the built-in roles.
	var listed struct {
		Permissions []struct {
			Key      string   `json:"key"`
			Requires []string `json:"requires"`
		} `json:"permissions"`
		Roles []role `json:"roles"`
	}
	w := request("GET", "/api/v1/team/roles", ownerSession.Token, "")
	expect(w, 200, "", "owner lists roles")
	if cache := w.Header().Get("Cache-Control"); !strings.Contains(cache, "no-store") {
		t.Fatalf("roles are private: Cache-Control %q", cache)
	}
	decode(w, &listed)
	if len(listed.Roles) != 4 || !listed.Roles[0].Builtin || listed.Roles[0].ID != nil || listed.Roles[0].Key != "staff" || len(listed.Permissions) != len(team.Catalogue()) {
		t.Fatalf("initial roles: %s", w.Body.String())
	}
	for _, p := range listed.Permissions {
		if p.Key == "orders.refund" && !slices.Equal(p.Requires, []string{"orders.write"}) {
			t.Fatalf("catalogue requirements: %+v", p)
		}
		if p.Requires == nil {
			t.Fatalf("requires is a list, never null: %s", w.Body.String())
		}
	}

	// Create, with DTO and catalogue validation.
	w = request("POST", "/api/v1/team/roles", ownerSession.Token, `{"name":"Support","description":"Answers order questions","permissions":["orders.read"]}`)
	expect(w, 200, "", "create role")
	var created role
	decode(w, &created)
	if created.ID == nil || created.Key != "custom" || created.Builtin || created.Name != "Support" || !slices.Equal(created.Permissions, []string{"orders.read"}) || created.Revision < 1 {
		t.Fatalf("created role: %s", w.Body.String())
	}
	rolePath := "/api/v1/team/roles/" + created.ID.String()
	for what, body := range map[string]string{
		"missing name":        `{"permissions":[]}`,
		"empty name":          `{"name":"","permissions":[]}`,
		"overlong name":       fmt.Sprintf(`{"name":%q,"permissions":[]}`, strings.Repeat("n", 61)),
		"missing permissions": `{"name":"No list"}`,
		"unknown property":    `{"name":"Extra","permissions":[],"store_id":"` + uuid.NewString() + `"}`,
	} {
		if w := request("POST", "/api/v1/team/roles", ownerSession.Token, body); w.Code != 422 {
			t.Errorf("%s: %d %s", what, w.Code, w.Body.String())
		}
	}
	expect(request("POST", "/api/v1/team/roles", ownerSession.Token, `{"name":"Owner","permissions":[]}`), 422, "invalid_role", "reserved name")
	expect(request("POST", "/api/v1/team/roles", ownerSession.Token, `{"name":"Admin","permissions":["settings.manage"]}`), 422, "invalid_permissions", "owner-only permission")
	expect(request("POST", "/api/v1/team/roles", ownerSession.Token, `{"name":"Refunds","permissions":["orders.refund"]}`), 422, "invalid_permissions", "missing requirement")
	expect(request("POST", "/api/v1/team/roles", ownerSession.Token, `{"name":"support","permissions":[]}`), 409, "role_name_taken", "duplicate name")

	// Members join: one with the custom role, one built-in Staff.
	teams := team.New(team.Deps{DB: db, Now: time.Now})
	w = request("POST", "/api/v1/team/invitations", ownerSession.Token, fmt.Sprintf(`{"email":%q,"role":"custom","role_id":%q,"grants":[]}`, support.Email, created.ID))
	expect(w, 200, "", "invite with a custom role")
	var invitation struct {
		Token string `json:"token"`
	}
	decode(w, &invitation)
	expect(request("POST", "/api/v1/team/invitations", ownerSession.Token, fmt.Sprintf(`{"email":%q,"role":"custom","grants":[]}`, staff.Email)), 422, "invalid_permissions", "custom without role_id")
	expect(request("POST", "/api/v1/team/invitations", ownerSession.Token, fmt.Sprintf(`{"email":%q,"role":"custom","role_id":%q,"grants":[]}`, staff.Email, uuid.New())), 409, "team_changed", "unknown role_id")
	expect(request("POST", "/api/v1/team/invitations", ownerSession.Token, fmt.Sprintf(`{"email":%q,"role":"custom","role_id":"not-a-uuid","grants":[]}`, staff.Email)), 422, "", "malformed role_id")

	var roster struct {
		Members []struct {
			UserID   uuid.UUID  `json:"user_id"`
			Role     string     `json:"role"`
			RoleID   *uuid.UUID `json:"role_id"`
			RoleName string     `json:"role_name"`
			Revision int64      `json:"revision"`
		} `json:"members"`
		Invitations []struct {
			Email    string     `json:"email"`
			Role     string     `json:"role"`
			RoleID   *uuid.UUID `json:"role_id"`
			RoleName string     `json:"role_name"`
		} `json:"invitations"`
	}
	decode(request("GET", "/api/v1/team", ownerSession.Token, ""), &roster)
	if len(roster.Invitations) != 1 || roster.Invitations[0].Role != "custom" || roster.Invitations[0].RoleID == nil || *roster.Invitations[0].RoleID != *created.ID || roster.Invitations[0].RoleName != "Support" {
		t.Fatalf("pending invitation in the roster: %+v", roster.Invitations)
	}
	expect(request("DELETE", rolePath, ownerSession.Token, fmt.Sprintf(`{"expected_revision":%d}`, created.Revision)), 409, "role_in_use", "delete a role an invitation carries")
	if _, err := teams.Accept(ctx, support.ID, invitation.Token); err != nil {
		t.Fatal(err)
	}
	staffInvite, err := teams.Invite(ctx, store, owner.ID, staff.Email, team.Assignment{Role: "staff"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = teams.Accept(ctx, staff.ID, staffInvite.Token); err != nil {
		t.Fatal(err)
	}
	decode(request("GET", "/api/v1/team", ownerSession.Token, ""), &roster)
	var supportRevision int64
	for _, member := range roster.Members {
		switch member.UserID {
		case support.ID:
			supportRevision = member.Revision
			if member.Role != "custom" || member.RoleID == nil || *member.RoleID != *created.ID || member.RoleName != "Support" {
				t.Fatalf("custom member in the roster: %+v", member)
			}
		case owner.ID, staff.ID:
			if member.RoleID != nil || member.RoleName != "" {
				t.Fatalf("built-in member carries a custom role: %+v", member)
			}
		}
	}
	decode(request("GET", "/api/v1/team/roles", ownerSession.Token, ""), &listed)
	if last := listed.Roles[len(listed.Roles)-1]; last.Members != 1 || last.Invitations != 0 || listed.Roles[0].Members != 1 {
		t.Fatalf("role usage: %+v", listed.Roles)
	}

	// Role management is owner-only for every employee, custom role or not.
	for _, session := range []accounts.Session{supportSession, staffSession} {
		for _, c := range [][3]string{
			{"GET", "/api/v1/team/roles", ""},
			{"POST", "/api/v1/team/roles", `{"name":"Mine","permissions":[]}`},
			{"PUT", rolePath, fmt.Sprintf(`{"name":"Mine","permissions":["orders.read","orders.write","orders.refund"],"expected_revision":%d}`, created.Revision)},
			{"DELETE", rolePath, fmt.Sprintf(`{"expected_revision":%d}`, created.Revision)},
			{"GET", "/api/v1/team", ""},
		} {
			if w := request(c[0], c[1], session.Token, c[2]); w.Code != 403 {
				t.Errorf("employee %s %s = %d: %s", c[0], c[1], w.Code, w.Body.String())
			}
		}
	}

	// The custom member may do exactly what base + orders.read map to.
	var access struct {
		Role        string   `json:"role"`
		RoleName    string   `json:"role_name"`
		Permissions []string `json:"permissions"`
	}
	w = request("GET", "/api/v1/team/access", supportSession.Token, "")
	expect(w, 200, "", "custom member access")
	decode(w, &access)
	want, _ := team.CustomPermissions([]string{"orders.read"})
	if access.Role != "custom" || access.RoleName != "Support" || !slices.Equal(access.Permissions, want) {
		t.Fatalf("custom member access: %s", w.Body.String())
	}
	allowed := func(method, path, token string) {
		t.Helper()
		// No Woo is connected in this test, so an allowed request fails later than authorization.
		if w := request(method, path, token, ""); w.Code == 401 || w.Code == 403 {
			t.Errorf("allowed %s %s = %d: %s", method, path, w.Code, w.Body.String())
		}
	}
	refused := func(method, path, token, body string) {
		t.Helper()
		if w := request(method, path, token, body); w.Code != 403 {
			t.Errorf("refused %s %s = %d: %s", method, path, w.Code, w.Body.String())
		}
	}
	allowed("GET", "/api/v1/orders", supportSession.Token)
	allowed("GET", "/api/v1/products", supportSession.Token)
	refused("GET", "/api/v1/customers", supportSession.Token, "")
	refused("GET", "/api/v1/discounts", supportSession.Token, "")
	refused("POST", "/api/v1/orders/12/status", supportSession.Token, `{"status":"completed"}`)
	refused("POST", "/api/v1/orders/12/refunds", supportSession.Token, "")
	refused("DELETE", "/api/v1/products/12", supportSession.Token, "")
	refused("GET", "/api/v1/store", supportSession.Token, "")
	refused("GET", "/api/v1/markets", supportSession.Token, "")

	// Editing the role applies on the member's next request, without a new session.
	w = request("PUT", rolePath, ownerSession.Token, fmt.Sprintf(`{"name":"Support","description":"","permissions":["customers.read"],"expected_revision":%d}`, created.Revision))
	expect(w, 200, "", "update role")
	var updated role
	decode(w, &updated)
	if updated.Revision <= created.Revision || updated.Members != 1 || !slices.Equal(updated.Permissions, []string{"customers.read"}) {
		t.Fatalf("updated role: %s", w.Body.String())
	}
	allowed("GET", "/api/v1/customers", supportSession.Token)
	refused("GET", "/api/v1/orders", supportSession.Token, "")
	expect(request("PUT", rolePath, ownerSession.Token, fmt.Sprintf(`{"name":"Support","permissions":[],"expected_revision":%d}`, created.Revision)), 409, "team_changed", "stale update")
	expect(request("PUT", rolePath, ownerSession.Token, `{"name":"Support","permissions":[]}`), 422, "", "update without a revision")
	expect(request("PUT", "/api/v1/team/roles/"+uuid.NewString(), ownerSession.Token, `{"name":"Ghost","permissions":[],"expected_revision":1}`), 409, "team_changed", "update a missing role")
	expect(request("DELETE", rolePath, ownerSession.Token, fmt.Sprintf(`{"expected_revision":%d}`, updated.Revision)), 409, "role_in_use", "delete a role a member holds")

	// Another store's owner cannot reach the role by its ID.
	_, strangerSession := signUp()
	otherStore := uuid.New()
	expect(request("PUT", rolePath, strangerSession.Token, fmt.Sprintf(`{"name":"Taken","permissions":[],"expected_revision":%d}`, updated.Revision)), 403, "", "another store's owner on this store")
	foreign := httptest.NewRequest("DELETE", rolePath, bytes.NewBufferString(fmt.Sprintf(`{"expected_revision":%d}`, updated.Revision)))
	foreign.Header.Set(identity.StoreHeader, otherStore.String())
	foreign.Header.Set("Content-Type", "application/json")
	foreign.AddCookie(&http.Cookie{Name: identity.CookieName, Value: strangerSession.Token})
	fw := httptest.NewRecorder()
	r.ServeHTTP(fw, foreign)
	expect(fw, 403, "", "a legacy store header cannot grant membership")

	// Moving the member to a built-in role frees the role for deletion.
	expect(request("PATCH", "/api/v1/team/members/"+support.ID.String(), ownerSession.Token, fmt.Sprintf(`{"role":"marketer","grants":[],"expected_revision":%d}`, supportRevision)), 200, "", "move the member to a built-in role")
	refused("GET", "/api/v1/customers", supportSession.Token, "")
	expect(request("DELETE", rolePath, ownerSession.Token, fmt.Sprintf(`{"expected_revision":%d}`, updated.Revision)), 200, "", "delete an unused role")
	decode(request("GET", "/api/v1/team/roles", ownerSession.Token, ""), &listed)
	if len(listed.Roles) != 4 {
		t.Fatalf("roles after deletion: %+v", listed.Roles)
	}
}
