package externalappstub

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	api "tabcommerce.io/api/serverruntime"
	jobs "tabcommerce.io/jobs/serverruntime"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// stub runs the app on loopback the way cmd/external-app-stub does, with a browser of its own.
type stub struct {
	*App
	t       *testing.T
	plain   *httptest.Server
	pages   *httptest.Server
	browser *http.Client
	logs    *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func newStub(t *testing.T, now func() time.Time) *stub {
	t.Helper()
	s := &stub{t: t, logs: &syncBuffer{}}
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.Handler().ServeHTTP(w, r) })
	s.plain, s.pages = httptest.NewUnstartedServer(serve), httptest.NewUnstartedServer(serve)
	app, err := New(Config{
		ClientID: "http://" + s.plain.Listener.Addr().String() + MetadataPath, PublicURL: "https://" + s.pages.Listener.Addr().String(),
		WebhookURL: "http://" + s.plain.Listener.Addr().String(), Name: "Sample app", Handle: "sample_app", Scopes: []string{"products.read", "orders.read"},
		Development: true, Logger: slog.New(slog.NewJSONHandler(s.logs, nil)), Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.App = app
	s.plain.Start()
	t.Cleanup(s.plain.Close)
	s.pages.StartTLS()
	t.Cleanup(s.pages.Close)
	s.browser = s.newBrowser()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); app.Run(ctx) }()
	t.Cleanup(func() { stop(); <-done })
	return s
}

func (s *stub) newBrowser() *http.Client {
	jar, err := cookiejar.New(nil)
	if err != nil {
		s.t.Fatal(err)
	}
	return &http.Client{Jar: jar, Transport: s.pages.Client().Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (s *stub) do(browser *http.Client, method, path string, form url.Values) (*http.Response, string) {
	s.t.Helper()
	req, err := http.NewRequestWithContext(s.t.Context(), method, s.pages.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		s.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := browser.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, string(body)
}

// connect confirms the store's address and returns the authorization the app asks for.
func (s *stub) connect(issuer, hint string, scopes ...string) url.Values {
	s.t.Helper()
	res, body := s.do(s.browser, "POST", "/connect", url.Values{"iss": {issuer}, "store_id": {hint}, "scope": scopes})
	target, err := url.Parse(res.Header.Get("Location"))
	if err != nil || res.StatusCode != http.StatusSeeOther || target.Scheme+"://"+target.Host+target.Path != issuer+"/oauth/authorize" {
		s.t.Fatalf("connect: %d %s %s", res.StatusCode, res.Header.Get("Location"), body)
	}
	return target.Query()
}

// back is the browser following the store's redirect.
func (s *stub) back(target string) (*http.Response, string) {
	s.t.Helper()
	path, ok := strings.CutPrefix(target, s.pages.URL)
	if !ok {
		s.t.Fatalf("redirect to %s", target)
	}
	return s.do(s.browser, "GET", path, nil)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(45 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out: " + what)
}

// The sample app against the real API, the real delivery worker and PostgreSQL: it installs from app_url,
// receives a signed event, reads the resource back, refreshes, changes its permissions and survives a
// refresh token reuse by asking for authorization again.
func TestStubInstallsAndReceivesSignedEvent(t *testing.T) {
	ctx := t.Context()
	db := pgtest.DB(t)
	storeID := pgtest.Store(t, db)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	issuer := "http://" + listener.Addr().String()
	for name, value := range map[string]string{
		"APP_ENV": "development", "ASSETS_DIR": t.TempDir(), "POSTGRES_DSN": db.Config().ConnString(), "SEALING_KEY": key.Encode(), "STOREFRONT_SEALING_PUBLIC_KEY": key.Public().Encode(),
		"PREVIEW_ORIGIN": "http://{token}.preview.example.test", "STOREFRONT_ORIGIN": "http://{handle}.example.test", "ADMIN_ORIGIN": issuer,
	} {
		t.Setenv(name, value)
	}
	engine, err := api.NewApp(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.ServiceContext.Close()
	admin := &http.Server{Handler: engine.Server.Handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = admin.Serve(listener) }()
	defer admin.Close()

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	owner, cookie := uuid.New(), uuid.NewString()
	exec("INSERT INTO users(id,email,name,password_hash,email_verified_at) VALUES($1,'owner@example.test','Owner','x',now())", owner)
	exec("INSERT INTO memberships(user_id,role) VALUES($1,'owner')", owner)
	exec("INSERT INTO sessions(token_hash,user_id,expires_at) VALUES(sha256($1::bytea),$2,now()+interval '1 hour')", cookie, owner)
	send := func(method, path string, in, out any) {
		t.Helper()
		raw, _ := json.Marshal(in)
		req, _ := http.NewRequestWithContext(ctx, method, issuer+"/api/v1/"+path, bytes.NewReader(raw))
		req.AddCookie(&http.Cookie{Name: "merqa_session", Value: cookie})
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode/100 != 2 || json.Unmarshal(body, &struct{ Data any }{out}) != nil {
			t.Fatalf("%s: %d %s", path, res.StatusCode, body)
		}
	}
	call := func(path string, in, out any) { t.Helper(); send("POST", path, in, out) }
	app := newStub(t, nil)
	// consent is the owner approving what the app asked for, through the consent page's two requests.
	consent := func(q url.Values) string {
		t.Helper()
		in := map[string]string{}
		for name := range q {
			in[name] = q.Get(name)
		}
		var preview struct {
			Consent struct {
				ManifestDigest string `json:"manifest_digest"`
			}
		}
		call("external-apps/authorizations/preview", in, &preview)
		in["manifest_digest"], in["decision"] = preview.Consent.ManifestDigest, "approve"
		var decided struct {
			RedirectTo string `json:"redirect_to"`
		}
		call("external-apps/authorizations", in, &decided)
		return decided.RedirectTo
	}
	install := func(scopes ...string) StoreStatus {
		t.Helper()
		if res, body := app.back(consent(app.connect(issuer, storeID.String(), scopes...))); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/" {
			t.Fatalf("callback: %d %s", res.StatusCode, body)
		}
		stores := app.Stores()
		if len(stores) != 1 || stores[0].State != StateConnected || stores[0].StoreID != storeID || strings.Join(stores[0].Scopes, " ") != strings.Join(scopes, " ") {
			t.Fatalf("stores: %+v", stores)
		}
		return stores[0]
	}

	// The Admin's link opens the app, which asks the person to check the address.
	var lookup struct {
		OpenURL string `json:"open_url"`
	}
	call("external-apps/lookup", map[string]string{"client_id": app.cfg.ClientID}, &lookup)
	if _, body := app.back(lookup.OpenURL); !strings.Contains(body, `class="address">`+issuer) {
		t.Fatalf("open page: %s", body)
	}
	first := install("products.read")
	hookID, err := uuid.Parse(first.Webhook)
	if err != nil {
		t.Fatalf("no webhook: %s", first.Webhook)
	}

	worker, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- jobs.Run(worker, func(func(context.Context) error) {}) }()
	defer func() { cancel(); <-done }()
	var created struct{ ID int64 }
	call("products", map[string]any{"name": "Mug", "idempotency_key": "stub-mug-12345678"}, &created)
	eventually(t, "a signed event and its read-back", func() bool {
		events := app.Stores()[0].Events
		return len(events) > 0 && events[0].Type == "product.changed" && events[0].Resource == created.ID && events[0].ReadBack == "read: Mug"
	})

	if err := app.Refresh(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if res, body := app.do(app.browser, "POST", "/stores/"+first.ID+"/products", url.Values{}); res.StatusCode != 200 || !strings.Contains(body, "First products: Mug;") {
		t.Fatal(res.StatusCode, body)
	}

	// Its own data on the store's resources. The owner sees the note, changes it, and is not overwritten.
	product := fmt.Sprint(created.ID)
	form := func(action, owner, resource, seen, note string) (int, string) {
		t.Helper()
		res, body := app.do(app.browser, "POST", "/stores/"+first.ID+"/"+action, url.Values{"owner": {owner}, "resource": {resource}, "seen": {seen}, "note": {note}})
		return res.StatusCode, body
	}
	if code, body := form("save-note", "product", product, "", "from the app"); code != 200 || !strings.Contains(body, "The note is saved") || !strings.Contains(body, `name="seen" value="from the app"`) {
		t.Fatal(code, body)
	}
	ownerWrites := func(note string) {
		t.Helper()
		var doc struct {
			Revision       string                       `json:"revision"`
			SchemaRevision string                       `json:"schema_revision"`
			Values         map[string]map[string]string `json:"values"`
		}
		send("GET", "metafields/product/"+product, nil, &doc)
		if doc.Values["app_sample_app"]["note"] != "from the app" {
			t.Fatalf("the owner sees %+v", doc.Values)
		}
		send("PATCH", "metafields/product/"+product, map[string]any{
			"idempotency_key": "owner-note-1", "expected_schema_revision": doc.SchemaRevision, "expected_revision": doc.Revision,
			"operations": []any{map[string]any{"op": "set", "namespace": "app_sample_app", "key": "note", "value": note}},
		}, nil)
	}
	ownerWrites("from the owner")
	if code, body := form("save-note", "product", product, "from the app", "from the app again"); code != 409 || !strings.Contains(body, "changed in the store") || !strings.Contains(body, `name="seen" value="from the owner"`) {
		t.Fatal(code, body)
	}
	if err := app.SaveNote(ctx, first.ID, "product", created.ID, "from the owner", "agreed"); err != nil {
		t.Fatal(err)
	}
	if err := app.SaveNote(ctx, first.ID, "shop", 0, "", "hello"); err != nil {
		t.Fatal(err)
	}
	if err := app.SaveNote(ctx, first.ID, "shop", 0, "hello", ""); err != nil {
		t.Fatal(err)
	}
	var shop fieldValues
	if _, err := app.Get(ctx, first.ID, "/app-metafields/shop/0", &shop); err != nil || shop.Revision != 2 || len(shop.Values) != 0 {
		t.Fatal("the note was not removed", shop, err)
	}
	exec("INSERT INTO commerce.orders(id,billing_address) VALUES(7,'{\"email\":\"buyer@example.test\"}')")
	if _, err := app.Note(ctx, first.ID, "order", 7); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatal("an order without orders.read", err)
	}
	if code, _ := form("note", "page", "1", "", ""); code != 400 {
		t.Fatal(code)
	}

	// More permissions, then fewer: the new grant replaces the old one, the subscription is kept.
	second := install("products.read", "orders.read")
	if second.Webhook != first.Webhook || second.InstallationID != first.InstallationID || second.ID != first.ID {
		t.Fatalf("authorizing again made another installation: %+v", second)
	}
	if err := app.SaveNote(ctx, first.ID, "order", 7, "", "packed"); err != nil {
		t.Fatal(err)
	}
	if note, err := app.Note(ctx, first.ID, "order", 7); err != nil || note != "packed" {
		t.Fatal(note, err)
	}
	// Taking the buyer's address off the order takes the app's fields on it as well.
	exec("UPDATE commerce.orders SET billing_address='{}' WHERE id=7")
	if note, err := app.Note(ctx, first.ID, "order", 7); err != nil || note != "" {
		t.Fatal("the note outlived the buyer's data", note, err)
	}
	if err := app.SimulateReuse(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if s := app.Stores()[0]; s.State != StateReauthorize {
		t.Fatal(s.State)
	}
	var state string
	if err := db.QueryRow(ctx, "SELECT credential_state FROM external_apps").Scan(&state); err != nil || state != "reauthorization_required" {
		t.Fatal(state, err)
	}
	if third := install("products.read"); third.InstallationID != first.InstallationID || third.Webhook != first.Webhook {
		t.Fatalf("recovery: %+v", third)
	}

	// Disconnecting uninstalls it: the store refuses the tokens at once and sends one last event.
	if err := app.Revoke(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Get(ctx, first.ID, "/identity", nil); err != ErrReauthorize {
		t.Fatal(err)
	}
	eventually(t, "the uninstall notice", func() bool {
		events := app.Stores()[0].Events
		last := events[len(events)-1]
		return last.Type == "app.uninstalled" && last.ReadBack == "tokens deleted"
	})
	if again := install("products.read"); again.InstallationID == first.InstallationID || again.Webhook == first.Webhook {
		t.Fatalf("installed again: %+v", again)
	}
	// The owner kept the data, so the app finds its field and its note again.
	if err := app.SaveNote(ctx, first.ID, "product", created.ID, "agreed", "welcome back"); err != nil {
		t.Fatal(err)
	}
	if logs := app.logs.String(); strings.Contains(logs, "mq_at_") || strings.Contains(logs, "mq_rt_") || strings.Contains(logs, app.hooks[hookID].secret) {
		t.Fatal("a credential reached the log")
	}
}

// fakeStore answers like a store, and wrongly where a test says so.
type fakeStore struct {
	*httptest.Server
	id, installation uuid.UUID

	mu        sync.Mutex
	discovery map[string]any
	requests  []string
	identity  uuid.UUID
	denied    bool
	drop      bool // take the refresh and lose the answer
	limited   bool
	secret    string
	hook      string
	listed    string // the ID of a subscription it says the app already has
	tokens    []url.Values
	note      string
	revision  int64
	conflicts int    // answer this many writes as if something else had changed first
	intruder  string // and this is what it wrote
	patches   []map[string]any
}

func newFakeStore(t *testing.T) *fakeStore {
	t.Helper()
	f := &fakeStore{id: uuid.New(), installation: uuid.New()}
	f.identity = f.id
	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)
	f.discovery = map[string]any{
		"issuer": f.URL, "authorization_endpoint": f.URL + "/oauth/authorize", "token_endpoint": f.URL + "/api/oauth/token", "revocation_endpoint": f.URL + "/api/oauth/revoke",
		"code_challenge_methods_supported": []string{"S256"}, "authorization_response_iss_parameter_supported": true, "merqa": map[string]string{"api_base": f.URL + "/api/public/v1"},
	}
	return f
}

func (f *fakeStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	data := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"data": v}) }
	path := strings.TrimPrefix(r.URL.Path, "/api/public/v1")
	switch {
	case path == "/.well-known/oauth-authorization-server":
		_ = json.NewEncoder(w).Encode(f.discovery)
	case path == "/api/oauth/token":
		_ = r.ParseForm()
		f.tokens = append(f.tokens, r.PostForm)
		if f.drop {
			f.drop = false
			panic(http.ErrAbortHandler)
		}
		n := strconv.Itoa(len(f.tokens))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "mq_at_" + n, "refresh_token": "mq_rt_" + n, "token_type": "Bearer", "expires_in": 3600, "scope": "products.read",
			"store_id": f.id, "installation_id": f.installation, "api_base": f.URL + "/api/public/v1",
		})
	case f.denied:
		w.WriteHeader(http.StatusUnauthorized)
	case f.limited:
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	case path == "/identity":
		data(map[string]any{"store_id": f.identity, "installation_id": f.installation, "client_id": f.tokens[0].Get("client_id")})
	case path == "/webhooks":
		if f.listed != "" {
			data([]any{map[string]any{"id": f.listed, "name": hookName, "revision": 1}})
			return
		}
		data([]any{})
	case strings.HasPrefix(path, "/webhooks/"):
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.hook, f.secret = strings.TrimPrefix(path, "/webhooks/"), in["signing_secret"].(string)
		data(in)
	case path == "/app-metafields/definitions":
		data([]any{})
	case strings.HasPrefix(path, "/app-metafields/definitions/"):
		data(map[string]any{})
	case strings.HasPrefix(path, "/app-metafields/") && r.Method == http.MethodPatch:
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.patches = append(f.patches, in)
		if f.conflicts > 0 {
			f.conflicts--
			f.revision++
			if f.intruder != "" {
				f.note = f.intruder
			}
			w.WriteHeader(http.StatusConflict)
			return
		}
		data(map[string]any{})
	case strings.HasPrefix(path, "/app-metafields/"):
		data(map[string]any{"revision": f.revision, "values": map[string]string{"note": f.note}})
	default:
		data(map[string]any{"name": "Mug"})
	}
}

func (f *fakeStore) count(request string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.requests {
		if r == request {
			n++
		}
	}
	return n
}

// with changes the store's behaviour between requests.
func (f *fakeStore) with(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func answer(q url.Values, issuer string) string {
	return CallbackPath + "?" + url.Values{"code": {"code"}, "state": {q.Get("state")}, "iss": {issuer}}.Encode()
}

func (s *stub) installed(f *fakeStore) StoreStatus {
	s.t.Helper()
	q := s.connect(f.URL, "", "products.read")
	if res, body := s.do(s.browser, "GET", answer(q, f.URL), nil); res.StatusCode != http.StatusSeeOther {
		s.t.Fatalf("install: %d %s", res.StatusCode, body)
	}
	return s.Stores()[0]
}

const tokenRequest = "POST /api/oauth/token"

// Every check an app has to make, proven by the request that skips it.
func TestStubRejectsMixUpAndBadSignatures(t *testing.T) {
	t.Run("a link shows nothing and contacts nobody", func(t *testing.T) {
		s, f := newStub(t, nil), newFakeStore(t)
		s.installed(f)
		before := len(f.requests)
		link := OpenPath + "?" + url.Values{"iss": {f.URL}, "store_id": {f.id.String()}}.Encode()
		_, stranger := s.do(s.newBrowser(), "GET", link, nil)
		if strings.Contains(stranger, f.installation.String()) || !strings.Contains(stranger, `class="address">`+f.URL) {
			t.Fatal("a link alone showed the store")
		}
		if _, known := s.do(s.browser, "GET", link, nil); !strings.Contains(known, f.installation.String()) {
			t.Fatal("the browser that connected the store does not see it")
		}
		if res, _ := s.do(s.newBrowser(), "POST", "/stores/"+s.Stores()[0].ID+"/refresh", url.Values{}); res.StatusCode != http.StatusNotFound {
			t.Fatal("another browser used the store's tokens", res.StatusCode)
		}
		if len(f.requests) != before {
			t.Fatal(f.requests[before:])
		}
		req, _ := http.NewRequestWithContext(t.Context(), "POST", s.pages.URL+"/connect", strings.NewReader(url.Values{"iss": {f.URL}, "scope": {"products.read"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		res, err := s.browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden || len(f.requests) != before {
			t.Fatal("another site confirmed the address", res.StatusCode)
		}
	})

	t.Run("store addresses", func(t *testing.T) {
		s := newStub(t, nil)
		for _, raw := range []string{"", "admin.example.com", "http://admin.example.com", "http://10.0.0.5", "http://localhost.example.com", "https://user@admin.example.com", "https://admin.example.com/x", "https://admin.example.com?x=1", "https://admin.example.com#x", "HTTPS://admin.example.com", "file:///etc/passwd"} {
			if got, err := s.issuerOrigin(raw); err == nil {
				t.Errorf("%q accepted as %q", raw, got)
			}
		}
		for _, raw := range []string{"https://admin.example.com", "https://example.com:8443", "http://localhost:8080", "http://admin.localhost:8080", "http://127.0.0.1:8080"} {
			if got, err := s.issuerOrigin(raw); err != nil || got != raw {
				t.Errorf("%q: %q %v", raw, got, err)
			}
		}
		s.cfg.Development = false
		for _, raw := range []string{"http://localhost:8080", "http://127.0.0.1:8080"} {
			if _, err := s.issuerOrigin(raw); err == nil {
				t.Errorf("%q accepted outside development", raw)
			}
		}
		// A public-looking https name that resolves to this machine is not contacted.
		for _, raw := range []string{"https://localhost:" + s.pages.URL[strings.LastIndex(s.pages.URL, ":")+1:], "https://127.0.0.1", "https://169.254.169.254"} {
			if _, err := s.discover(t.Context(), raw); err == nil || !strings.Contains(err.Error(), "public HTTPS endpoint required") {
				t.Errorf("%s: %v", raw, err)
			}
		}
	})

	t.Run("discovery that points elsewhere", func(t *testing.T) {
		for field, value := range map[string]any{
			"issuer": "https://admin.other.example", "authorization_endpoint": "https://other.example/oauth/authorize", "token_endpoint": "https://other.example/api/oauth/token",
			"revocation_endpoint": "", "code_challenge_methods_supported": []string{"plain"}, "authorization_response_iss_parameter_supported": false, "merqa": map[string]string{"api_base": "https://other.example/api"},
		} {
			s, f := newStub(t, nil), newFakeStore(t)
			f.discovery[field] = value
			if res, _ := s.do(s.browser, "POST", "/connect", url.Values{"iss": {f.URL}, "scope": {"products.read"}}); res.StatusCode != http.StatusBadGateway || len(s.pending) != 0 {
				t.Errorf("%s: %d", field, res.StatusCode)
			}
		}
	})

	t.Run("callback", func(t *testing.T) {
		for name, change := range map[string]func(s *stub, q url.Values, issuer string) (*http.Client, string){
			"another store's iss": func(s *stub, q url.Values, _ string) (*http.Client, string) {
				return s.browser, answer(q, "https://admin.other.example")
			},
			"no iss": func(s *stub, q url.Values, _ string) (*http.Client, string) { return s.browser, answer(q, "") },
			"two iss": func(s *stub, q url.Values, issuer string) (*http.Client, string) {
				return s.browser, answer(q, issuer) + "&iss=https%3A%2F%2Fadmin.other.example"
			},
			"unknown state": func(s *stub, _ url.Values, issuer string) (*http.Client, string) {
				return s.browser, answer(url.Values{"state": {"wrong"}}, issuer)
			},
			"another browser": func(s *stub, q url.Values, issuer string) (*http.Client, string) {
				// It has a session of its own: the link is an attacker's finished authorization.
				other := s.newBrowser()
				s.do(other, "POST", "/connect", url.Values{"iss": {issuer}, "scope": {"products.read"}})
				return other, answer(q, issuer)
			},
			"denied": func(s *stub, q url.Values, issuer string) (*http.Client, string) {
				return s.browser, CallbackPath + "?" + url.Values{"error": {"access_denied"}, "state": {q.Get("state")}, "iss": {issuer}}.Encode()
			},
		} {
			s, f := newStub(t, nil), newFakeStore(t)
			q := s.connect(f.URL, "", "products.read")
			browser, path := change(s, q, f.URL)
			if res, _ := s.do(browser, "GET", path, nil); res.StatusCode != http.StatusBadRequest || f.count(tokenRequest) != 0 || len(s.Stores()) != 0 {
				t.Errorf("%s: %d, %d token requests", name, res.StatusCode, f.count(tokenRequest))
			}
		}
		// A state works once, and the verifier sent matches the challenge shown.
		s, f := newStub(t, nil), newFakeStore(t)
		q := s.connect(f.URL, f.id.String(), "products.read")
		for _, want := range []int{http.StatusSeeOther, http.StatusBadRequest} {
			if res, _ := s.do(s.browser, "GET", answer(q, f.URL), nil); res.StatusCode != want {
				t.Fatal(res.StatusCode)
			}
		}
		sum := sha256.Sum256([]byte(f.tokens[0].Get("code_verifier")))
		if len(f.tokens) != 1 || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) {
			t.Fatal("PKCE")
		}
		// An expired state.
		now := time.Now()
		late := newStub(t, func() time.Time { return now })
		q = late.connect(f.URL, "", "products.read")
		now = now.Add(pendingFor)
		if res, _ := late.do(late.browser, "GET", answer(q, f.URL), nil); res.StatusCode != http.StatusBadRequest || len(late.Stores()) != 0 {
			t.Fatal(res.StatusCode)
		}
	})

	t.Run("another store's identity", func(t *testing.T) {
		s, f := newStub(t, nil), newFakeStore(t)
		q := s.connect(f.URL, uuid.NewString(), "products.read")
		if res, _ := s.do(s.browser, "GET", answer(q, f.URL), nil); res.StatusCode != http.StatusBadRequest || len(s.Stores()) != 0 {
			t.Fatal("the link named another store", res.StatusCode)
		}
		f.identity = uuid.New()
		q = s.connect(f.URL, "", "products.read")
		if res, _ := s.do(s.browser, "GET", answer(q, f.URL), nil); res.StatusCode != http.StatusBadRequest || s.Stores()[0].State == StateConnected || f.count("GET /api/public/v1/webhooks") != 0 {
			t.Fatal("tokens of another store were used", res.StatusCode)
		}
	})

	t.Run("tokens", func(t *testing.T) {
		now := time.Now()
		var clock sync.Mutex
		s, f := newStub(t, func() time.Time { clock.Lock(); defer clock.Unlock(); return now }), newFakeStore(t)
		pass := func(d time.Duration) { clock.Lock(); now = now.Add(d); clock.Unlock() }
		id, ctx := s.installed(f).ID, t.Context()
		get := func() error { _, err := s.Get(ctx, id, "/products", nil); return err }
		if err := get(); err != nil || f.count(tokenRequest) != 1 {
			t.Fatal("refreshed a valid token", err)
		}
		// A lost answer is retried once with the same token, and a request that needs it starts it.
		pass(time.Hour)
		f.with(func() { f.drop = true })
		if err := get(); err != nil || len(f.tokens) != 3 || f.tokens[1].Get("refresh_token") != "mq_rt_1" || f.tokens[2].Get("refresh_token") != "mq_rt_1" {
			t.Fatal(err, f.tokens)
		}
		// A 429 is waited out.
		f.with(func() { f.limited = true })
		_ = get()
		sent := f.count("GET /api/public/v1/products")
		if err := get(); err == nil || f.count("GET /api/public/v1/products") != sent {
			t.Fatal("a request before Retry-After", err)
		}
		pass(30 * time.Second)
		f.with(func() { f.limited = false })
		if err := get(); err != nil {
			t.Fatal(err)
		}
		// A 401 ends it: no retry, no refresh, nothing more.
		f.with(func() { f.denied = true })
		if err := get(); err != ErrReauthorize {
			t.Fatal(err)
		}
		sent = len(f.requests)
		if err := get(); err != ErrReauthorize || len(f.requests) != sent {
			t.Fatal("a request after 401", err)
		}
	})

	t.Run("a resource that changes while the app writes", func(t *testing.T) {
		for name, tc := range map[string]struct {
			conflicts int
			intruder  string
			patches   int
			want      string
		}{
			"another field changed":   {1, "", 2, ""},
			"the note itself changed": {1, "the owner's", 1, ErrNoteChanged.Error()},
			"it never settles":        {9, "", 3, "keeps changing"},
		} {
			s, f := newStub(t, nil), newFakeStore(t)
			id := s.installed(f).ID
			f.with(func() { f.note, f.revision, f.conflicts, f.intruder = "mine", 4, tc.conflicts, tc.intruder })
			err := s.SaveNote(t.Context(), id, "product", 7, "mine", "new")
			if (tc.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.want) || len(f.patches) != tc.patches {
				t.Errorf("%s: %v, %d writes", name, err, len(f.patches))
			}
			for i, p := range f.patches {
				if p["expected_revision"] != float64(4+i) {
					t.Errorf("%s: write %d named revision %v", name, i, p["expected_revision"])
				}
			}
		}
	})

	t.Run("events", func(t *testing.T) {
		s, f := newStub(t, nil), newFakeStore(t)
		s.installed(f)
		event := uuid.New()
		body := fmt.Sprintf(`{"id":%q,"version":1,"type":"product.changed","store_id":%q,"time":"2026-12-12T00:00:00Z","resource":{"id":7}}`, event, f.id)
		sign := func(secret string, at time.Time, body string) string {
			mac := hmac.New(sha256.New, []byte(secret))
			fmt.Fprintf(mac, "%d.%s", at.Unix(), body)
			return fmt.Sprintf("t=%d,v1=%s", at.Unix(), hex.EncodeToString(mac.Sum(nil)))
		}
		send := func(hook, signature, body string) int {
			t.Helper()
			req, _ := http.NewRequestWithContext(t.Context(), "POST", s.plain.URL+WebhookPath+hook, strings.NewReader(body))
			req.Header.Set("X-Merqa-Signature", signature)
			req.Header.Set("X-Merqa-Event-ID", event.String())
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			return res.StatusCode
		}
		now := time.Now()
		good := sign(f.secret, now, body)
		other := strings.Replace(body, f.id.String(), uuid.NewString(), 1)
		for name, tc := range map[string]struct {
			hook, signature, body string
			want                  int
		}{
			"unknown webhook": {uuid.NewString(), good, body, 404},
			"no signature":    {f.hook, "", body, 401},
			"wrong secret":    {f.hook, sign("other", now, body), body, 401},
			"changed body":    {f.hook, good, strings.Replace(body, `"id":7`, `"id":8`, 1), 401},
			"changed time":    {f.hook, strings.Replace(good, "t=", "t=1", 1), body, 401},
			"old":             {f.hook, sign(f.secret, now.Add(-6*time.Minute), body), body, 401},
			"future":          {f.hook, sign(f.secret, now.Add(6*time.Minute), body), body, 401},
			"another store":   {f.hook, sign(f.secret, now, other), other, 422},
		} {
			if got := send(tc.hook, tc.signature, tc.body); got != tc.want {
				t.Errorf("%s: %d", name, got)
			}
		}
		if n := len(s.Stores()[0].Events); n != 0 || f.count("GET /api/public/v1/products/7") != 0 {
			t.Fatal("a refused event was worked on", n)
		}
		for range 3 {
			if got := send(f.hook, good, body); got != 204 {
				t.Fatal(got)
			}
		}
		eventually(t, "read-back", func() bool { e := s.Stores()[0].Events; return len(e) == 1 && e[0].ReadBack == "read: Mug" })
		// A late uninstall notice of an earlier installation must not cost the new one its tokens.
		old := f.hook
		f.with(func() { f.installation = uuid.New() })
		s.installed(f)
		late, notice := event, uuid.New()
		event = notice
		gone := strings.NewReplacer("product.changed", "app.uninstalled", late.String(), notice.String()).Replace(body)
		if got := send(old, sign(s.hooks[uuid.MustParse(old)].secret, now, gone), gone); got != 204 {
			t.Fatal(got)
		}
		eventually(t, "the late notice", func() bool { return strings.HasPrefix(s.Stores()[0].Events[1].ReadBack, "ignored") })
		if state := s.Stores()[0].State; state != StateConnected {
			t.Fatal(state)
		}
		if e := s.Stores()[0].Events[0]; e.Duplicates != 2 || f.count("GET /api/public/v1/products/7") != 1 {
			t.Fatalf("%+v", e)
		}
	})
}
