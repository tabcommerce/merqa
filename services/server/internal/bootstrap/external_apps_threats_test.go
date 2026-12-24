package bootstrap

import (
	"crypto/sha256"
	"encoding/base64"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// What only the composed process can show (external-apps.md §15): the storefront's host answers none of
// the app surface even to a valid credential (T7, T12), anonymous callers cannot make the store query its
// database or call out (T2), and one store's credentials mean nothing to another (T6).
func TestExternalAppThreatsAtTheComposedProcess(t *testing.T) {
	first, second, app := startEngine(t), startEngine(t), startSample(t)
	form := http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}
	verifier := strings.Repeat("v", 43)
	redeem := func(e *engine, q url.Values, code string) (int, string) {
		t.Helper()
		res, body := e.request("POST", "", "/api/oauth/token", form, url.Values{
			"grant_type": {"authorization_code"}, "client_id": {app.client}, "redirect_uri": {q.Get("redirect_uri")}, "code": {code}, "code_verifier": {verifier},
		}.Encode())
		return res.StatusCode, body
	}
	// An authorization whose code this test keeps instead of handing it to the app.
	grant := func(e *engine) (url.Values, string) {
		t.Helper()
		q := app.ask(e, "products.read")
		q.Set("code_challenge", challengeOf(verifier))
		answer, err := url.Parse(e.consent(q))
		if err != nil {
			t.Fatal(err)
		}
		if answer.Query().Get("iss") != e.issuer {
			t.Fatalf("the answer names %q", answer.Query().Get("iss"))
		}
		return q, answer.Query().Get("code")
	}
	accessToken := regexp.MustCompile(`"access_token":"(mq_at_[^"]+)"`)

	t.Run("a code and a token work at the store that issued them only", func(t *testing.T) {
		q, code := grant(first)
		if status, body := redeem(second, q, code); status != 400 || !strings.Contains(body, `"invalid_grant"`) {
			t.Fatalf("another store took the code: %d %s", status, body)
		}
		status, body := redeem(first, q, code)
		match := accessToken.FindStringSubmatch(body)
		if status != 200 || match == nil || !strings.Contains(body, first.id.String()) {
			t.Fatalf("its own store after the wrong one: %d", status)
		}
		bearer := http.Header{"Authorization": {"Bearer " + match[1]}}
		if res, _ := first.request("GET", "", "/api/public/v1/products", bearer, ""); res.StatusCode != 200 {
			t.Fatal("the token at its own store", res.StatusCode)
		}
		if res, _ := second.request("GET", "", "/api/public/v1/products", bearer, ""); res.StatusCode != 401 {
			t.Fatal("the token at another store", res.StatusCode)
		}
		// The storefront, where theme scripts run, is not the app's surface either.
		if res, _ := first.request("GET", shopHost, "/api/public/v1/products", bearer, ""); res.StatusCode != 404 {
			t.Fatal("the token at the storefront's host", res.StatusCode)
		}
	})

	t.Run("the app refuses an answer that came from another store", func(t *testing.T) {
		q := app.ask(first, "products.read")
		answer, err := url.Parse(first.consent(q))
		if err != nil {
			t.Fatal(err)
		}
		mixed := answer.Query()
		mixed.Set("iss", second.issuer)
		answer.RawQuery = mixed.Encode()
		if status, body := app.back(answer.String()); status != 400 || len(app.Stores()) != 0 {
			t.Fatalf("%d %s %+v", status, body, app.Stores())
		}
	})

	owned := []struct{ method, path string }{
		{"GET", "/.well-known/oauth-authorization-server"}, {"GET", "/oauth/authorize"}, {"POST", "/api/oauth/token"}, {"POST", "/api/oauth/revoke"},
		{"POST", "/api/oauth/app-session"}, {"GET", "/api/v1/external-apps/workspace"},
		{"GET", "/api/v1/external-apps/extensions"}, {"POST", "/api/v1/external-apps/placements/checkout"},
		{"GET", "/api/v1/external-apps"}, {"POST", "/api/v1/external-apps/lookup"}, {"GET", "/api/v1/external-apps/directory"},
		{"POST", "/api/v1/external-apps/authorizations/preview"}, {"POST", "/api/v1/external-apps/authorizations"}, {"GET", "/api/public/v1/identity"},
	}
	t.Run("the storefront host answers none of it, signed in or not", func(t *testing.T) {
		for _, header := range []http.Header{nil, {"Cookie": {"merqa_session=" + first.session}}} {
			for _, r := range owned {
				res, _ := first.request(r.method, shopHost, r.path, header, "")
				if res.StatusCode != 404 || len(res.Cookies()) != 0 {
					t.Errorf("%s %s: %d, cookies %v", r.method, r.path, res.StatusCode, res.Cookies())
				}
			}
		}
	})

	t.Run("anonymous requests cause no query and no outbound request", func(t *testing.T) {
		q := app.ask(first, "products.read")
		hits := app.hits.Load()
		quiet := func(name string, requests int, send func() int, want ...int) {
			t.Helper()
			first.sql.settle(t, 500*time.Millisecond)
			for range requests {
				status, known := send(), false
				for _, code := range want {
					known = known || status == code
				}
				if !known {
					t.Fatalf("%s: %d", name, status)
				}
			}
			for _, s := range first.sql.take() {
				t.Errorf("%s: %.200s", name, s.text)
			}
		}
		get := func(path string) func() int {
			return func() int { res, _ := first.request("GET", "", path, nil, ""); return res.StatusCode }
		}
		post := func(path string, header http.Header, body string) func() int {
			return func() int { res, _ := first.request("POST", "", path, header, body); return res.StatusCode }
		}
		quiet("discovery", 50, get("/.well-known/oauth-authorization-server"), 200)
		quiet("authorization redirect", 50, get("/oauth/authorize?"+q.Encode()), 303)
		quiet("consent page", 50, get("/admin/oauth/authorize?"+q.Encode()), 200)
		preview := `{"client_id":"` + app.client + `"}`
		for _, path := range []string{"authorizations/preview", "authorizations", "lookup"} {
			quiet(path, 20, post("/api/v1/external-apps/"+path, http.Header{"Content-Type": {"application/json"}}, preview), 401)
		}
		quiet("directory", 20, get("/api/v1/external-apps/directory"), 401)
		quiet("malformed token request", 20, post("/api/oauth/token", form, "grant_type=refresh_token&client_id=x&refresh_token=mq_rt_short"), 400)

		// A well-formed guess may be looked up, but only as often as the limit admits.
		guess := url.Values{"grant_type": {"refresh_token"}, "client_id": {app.client}, "refresh_token": {"mq_rt_" + strings.Repeat("A", 64)}}.Encode()
		limited := false
		for range 31 {
			limited = limited || post("/api/oauth/token", form, guess)() == 429
		}
		if !limited {
			t.Fatal("31 guesses in a minute met no limit")
		}
		quiet("guesses over the limit", 300, post("/api/oauth/token", form, guess), 429)
		if n := app.hits.Load() - hits; n != 0 {
			t.Errorf("anonymous callers made the store call out %d times", n)
		}
	})
}

// INV-NO-FEATURE-GATE: the engine treats a paid app's store and an unpaid one alike. Nothing in the app
// packages reads the control plane, names an entitlement, or decides by which app it is.
func TestEngineHasNoAppEntitlementCheck(t *testing.T) {
	roots := []string{"packages/go/platform/externalapp", "services/api/internal/modules/externalapps", "services/api/internal/http/routes/externalapps", "services/api/internal/http/routes/oauth"}
	files := 0
	for _, root := range roots {
		err := filepath.WalkDir(filepath.Join("../../../..", root), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			files++
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, problem := range entitlementChecks(file) {
				t.Errorf("%s: %s", path, problem)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 10 {
		t.Fatalf("scanned only %d files", files)
	}
	// The scan itself, against the ways a gate would be written.
	for _, gate := range []string{
		`import "tabcommerce.io/platform/hostsignal"`,
		`func f() string { return os.Getenv("MERQA_HOST_URL") }`,
		`func f(a App) bool { return a.ClientID == "https://apps.example.com/hello/client.json" }`,
		`func f(a App) bool { switch a.Handle { case "hello": return true }; return false }`,
		`func f(a App) bool { return strings.HasPrefix(a.ClientID, "https://apps.merqa.com/") }`,
		`var paid = map[string]bool{"https://apps.example.com/hello/client.json": true}`,
		`func f(s Store) bool { return s.Entitled }`,
		`func checkLicense() {}`,
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "gate.go", "package gate\n"+gate, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if len(entitlementChecks(file)) == 0 {
			t.Errorf("the scan missed %s", gate)
		}
	}
}

var (
	entitlementWord = regexp.MustCompile(`(?i)entitle|licen[cs]|billing|\bpaid|premium|subscri(ber|ption)_?(status|state)|trial`)
	controlPlane    = regexp.MustCompile(`MERQA_(HOST|CONTROL)|hostsignal|merqa-host`)
	appIdentity     = regexp.MustCompile(`(?i)^(client_?id|handle|namespace)$`)
)

func entitlementChecks(file *ast.File) (problems []string) {
	namesApp := func(e ast.Expr) bool {
		switch e := e.(type) {
		case *ast.SelectorExpr:
			return appIdentity.MatchString(e.Sel.Name)
		case *ast.Ident:
			return appIdentity.MatchString(e.Name)
		}
		return false
	}
	literal := func(e ast.Expr) bool {
		l, ok := e.(*ast.BasicLit)
		return ok && l.Kind == token.STRING && len(l.Value) > 2 // an empty string asks whether it is set
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			if entitlementWord.MatchString(n.Name) {
				problems = append(problems, "names "+n.Name)
			}
		case *ast.BasicLit:
			if n.Kind == token.STRING && (controlPlane.MatchString(n.Value) || entitlementWord.MatchString(n.Value)) {
				problems = append(problems, "mentions "+n.Value)
			}
			if n.Kind == token.STRING && regexp.MustCompile("^[\"`]https://").MatchString(n.Value) {
				problems = append(problems, "names an address: "+n.Value)
			}
		case *ast.BinaryExpr:
			if (n.Op == token.EQL || n.Op == token.NEQ) && (namesApp(n.X) && literal(n.Y) || namesApp(n.Y) && literal(n.X)) {
				problems = append(problems, "decides by one app's identity")
			}
		case *ast.SwitchStmt:
			if n.Tag != nil && namesApp(n.Tag) {
				problems = append(problems, "switches on an app's identity")
			}
		case *ast.CallExpr:
			for i, arg := range n.Args {
				if namesApp(arg) && i == 0 && len(n.Args) == 2 && literal(n.Args[1]) {
					if f, ok := n.Fun.(*ast.SelectorExpr); ok && strings.HasPrefix(f.Sel.Name, "Has") {
						problems = append(problems, "matches an app's identity")
					}
				}
			}
		}
		return true
	})
	return problems
}

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
