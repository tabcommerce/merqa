package bootstrap

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func (f *hostSSOFixture) supportTicket(scope string) string {
	return f.ticket(func(c map[string]any) {
		c["sub"], c["role"], c["act"], c["scope"] = "support@merqa.invalid", "support", "Kim Lee", scope
	})
}

func TestSupportAdmin(t *testing.T) {
	for _, env := range []string{"development", "production"} {
		t.Run(env, func(t *testing.T) {
			f := newHostSSOFixture(t, false)
			f.sc.Config.Environment = env
			f.router = newRouter(f.sc)
			if w := f.enter("untrusted"); w.Code != 404 {
				t.Fatal(w.Code)
			}
			f.trust()
			view := sessionCookie(t, f.enter(f.supportTicket("view"))).Value
			edit := sessionCookie(t, f.enter(f.supportTicket("edit"))).Value
			check := func(token, method, path, body string, status int, contains string) string {
				t.Helper()
				w := f.adminAs(token, f.store, method, "/api/v1/"+path, body)
				if w.Code != status || !strings.Contains(w.Body.String(), contains) {
					t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
				}
				return w.Body.String()
			}
			check(view, "GET", "account", "", 200, `"support_scope":"view"`)
			check(view, "GET", "stores", "", 200, `"role":"support"`)
			check(view, "GET", "team/access", "", 200, `"products.read"`)
			check(view, "GET", "products", "", 200, "")
			check(view, "GET", "instance", "", 200, "")
			const id = "91349d04-a93c-423a-b25d-f5e4d7dfa21a"
			check(edit, "PUT", "themes/"+id+"/files", `{"files":[{"path":"sections/test.liquid","content":"code","expected_sha256":""}]}`, 403, "support_forbidden")
			check(edit, "PUT", "themes/"+id+"/files", `{"files":[{"path":"config/checkout.json","content":"{}","expected_sha256":""}]}`, 404, "")
			check(edit, "PUT", "themes/"+id+"/files", `{"files":[{"path":"templates/page.a.json","delete":true,"expected_sha256":""},{"path":"templates/page.b.json","delete":true,"expected_sha256":""}]}`, 403, "support_forbidden")
			check(view, "POST", "themes/"+id+"/preview-sessions", `{"kind":"link"}`, 403, "support_forbidden")
			check(edit, "PUT", "preview-sessions/"+id+"/overlay", `{"sequence":1,"files":{}}`, 403, "support_forbidden")
			for _, kind := range []string{"tags", "brands", "collections"} {
				check(view, "GET", "content/"+kind, "", 200, "")
			}
			check(view, "GET", "content/pages", "", 200, "")
			if _, err := f.db.Exec(t.Context(), `INSERT INTO commerce.orders(id,number,order_key,source,order_state,funds_state,currency,price_decimals,total_amount,billing_address,created_at)
				VALUES(1,'1001','private-order-key','checkout','processing','paid','EUR',2,10,'{"first_name":"Ada","email":"ada@example.test"}',now())`); err != nil {
				t.Fatal(err)
			}
			check(view, "GET", "orders", "", 200, "1001")
			if strings.Contains(check(view, "GET", "orders/1", "", 200, "Ada"), "private-order-key") {
				t.Fatal("order read exposed the customer access key")
			}
			check(view, "GET", "external-apps", "", 200, "")
			check(view, "GET", "payment-enrollments", "", 200, "")
			check(view, "GET", "commerce/payments", "", 200, "enabled")
			check(edit, "PUT", "commerce/payments", "{}", 403, "support_forbidden")
			check(edit, "POST", "orders/1/notes", `{"text":"private","customer_note":true}`, 403, "support_forbidden")
			check(edit, "POST", "orders/1/notes", `{"text":"private","customer_note":false}`, 200, "private")
			check(view, "GET", "orders/1", "", 200, "private")
			check(edit, "GET", "activity", "", 200, "Kim Lee")
			check(edit, "POST", "menus", `{"entry":{"title":"Support menu","slug":"support","items":[]},"idempotency_key":"support-menu-1234"}`, 201, "Support menu")
			check(view, "POST", "products", "{}", 403, "support_forbidden")
			check(edit, "GET", "team", "", 403, "support_forbidden")
			check(edit, "POST", "products/csv/export", "", 403, "support_forbidden")
			created := check(edit, "POST", "products", `{"name":"Mug","type":"simple","regular_price":"20","status":"draft","idempotency_key":"support-product-1234"}`, 201, "Mug")
			var result struct{ Data struct{ ID int64 } }
			if err := json.Unmarshal([]byte(created), &result); err != nil {
				t.Fatal(err)
			}
			path := fmt.Sprintf("products/%d", result.Data.ID)
			check(edit, "PATCH", path, `{"product":{"name":"Cup"}}`, 200, "Cup")
			check(view, "GET", path, "", 200, "Cup")
			for _, token := range []string{edit, view} {
				check(token, "POST", "account/sign-out", "", 204, "")
				check(token, "GET", "account", "", 401, "")
			}
			raw := check(f.session.Token, "GET", "activity", "", 200, "Kim Lee")
			if !strings.Contains(raw, "order.add_note") || strings.Count(raw, `"user_name":"Merqa support · Kim Lee"`) < 7 {
				t.Fatal(raw)
			}
		})
	}
}

// A new route must be explicitly classified even though runtime defaults to deny.
// Exercise the same session middleware on the full development registry.
func TestSupportEveryAdminRoute(t *testing.T) {
	f := newHostSSOFixture(t, false)
	f.trust()
	router := buildRouter(f.sc)
	f.router = router
	param := regexp.MustCompile(`\{[^}]+\}`)
	for _, scope := range []string{"view", "edit"} {
		token := sessionCookie(t, f.enter(f.supportTicket(scope))).Value
		matrix, err := os.ReadFile("testdata/support-routes.txt")
		if err != nil {
			t.Fatal(err)
		}
		decisions := map[string]string{}
		for _, line := range strings.Split(strings.TrimSpace(string(matrix)), "\n") {
			decision, key, _ := strings.Cut(line, " ")
			if decisions[key] != "" {
				t.Fatal("duplicate decision", key)
			}
			decisions[key] = decision
		}
		err = chi.Walk(router, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			if !strings.HasPrefix(path, "/api/v1/") {
				return nil
			}
			key := method + " " + path
			decision := decisions[key]
			delete(decisions, key)
			if decision != "view" && decision != "edit" && decision != "deny" {
				t.Errorf("missing support decision for %s", key)
				return nil
			}
			target := param.ReplaceAllString(path, "123")
			target = strings.NewReplacer("/content/123", "/content/pages", "/commerce/123", "/commerce/taxes", "/shipping/123", "/shipping/save-option").Replace(target)
			if path == "/api/v1/account/sign-out" {
				return nil
			}
			w := f.adminAs(token, f.store, method, target, "")
			denied := w.Code == 403 && strings.Contains(w.Body.String(), "support_forbidden")
			wantDenied := decision == "deny" || decision == "edit" && scope == "view"
			if denied != wantDenied || (!wantDenied && (w.Code == 401 || w.Code == 403)) {
				t.Errorf("%s %s want %s, got %d %.100s", scope, key, decision, w.Code, w.Body.String())
			}
			return nil
		})
		if err != nil || len(decisions) > 0 {
			t.Fatal(err, decisions)
		}
	}
}
