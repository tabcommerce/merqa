package bootstrap

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	api "tabcommerce.io/api/serverruntime"
	jobs "tabcommerce.io/jobs/serverruntime"
	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/platform/wake"
	"tabcommerce.io/server/internal/testing/externalappstub"
	storefront "tabcommerce.io/storefront/serverruntime"
)

// sqlLog sits between one store's process and PostgreSQL and records every statement the process
// executes, whichever pool or service sends it. The test's own pool does not go through it.
type sqlLog struct {
	address string
	mu      sync.Mutex
	seen    []statement
}

type statement struct {
	at   time.Time
	text string
}

func newSQLLog(t *testing.T, server string) *sqlLog {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	l := &sqlLog{address: listener.Addr().String()}
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go l.relay(client, server)
		}
	}()
	return l
}

func (l *sqlLog) relay(client net.Conn, server string) {
	defer client.Close()
	db, err := net.Dial("tcp", server)
	if err != nil {
		return
	}
	defer db.Close()
	go func() { _, _ = io.Copy(client, db); _ = client.Close() }()
	text, portals := map[string]string{}, map[string]string{}
	header := make([]byte, 5)
	for started := false; ; {
		size := header[1:5]
		if !started {
			size = header[:4] // the startup message has no type byte
		}
		head := header
		if !started {
			head = size
		}
		if _, err := io.ReadFull(client, head); err != nil {
			return
		}
		body := make([]byte, binary.BigEndian.Uint32(size)-4)
		if _, err := io.ReadFull(client, body); err != nil {
			return
		}
		if started {
			name, rest, _ := strings.Cut(string(body), "\x00")
			second, _, _ := strings.Cut(rest, "\x00")
			switch head[0] {
			case 'P':
				text[name] = second
			case 'B':
				portals[name] = text[second]
			case 'Q':
				l.add(name)
			case 'E':
				l.add(portals[name])
			}
		} else {
			started = binary.BigEndian.Uint32(body) == 3<<16
		}
		if _, err := db.Write(append(slices.Clone(head), body...)); err != nil {
			return
		}
	}
}

func (l *sqlLog) add(text string) {
	// pgconn.Ping sends this comment when the pool checks a connection.
	if text == "-- ping" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = append(l.seen, statement{time.Now(), text})
}

// take returns the statements since the last call.
func (l *sqlLog) take() []statement {
	l.mu.Lock()
	defer l.mu.Unlock()
	seen := l.seen
	l.seen = nil
	return seen
}

// settle waits until the process has been silent for a while.
func (l *sqlLog) settle(t *testing.T, silence time.Duration) {
	t.Helper()
	for deadline, quiet := time.Now().Add(30*time.Second), time.Now(); time.Since(quiet) < silence; time.Sleep(20 * time.Millisecond) {
		if len(l.take()) > 0 {
			quiet = time.Now()
		}
		if time.Now().After(deadline) {
			t.Fatal("the store keeps querying")
		}
	}
}

const shopHost = "shop.test"

// engine is one store as merqa-server composes it: the same host dispatch in front of the same API,
// storefront and Jobs, sharing one pool and one scheduler. The payment child process is left out.
type engine struct {
	t       *testing.T
	db      *pgxpool.Pool
	id      uuid.UUID
	issuer  string
	session string
	sql     *sqlLog
	stop    func()
}

func startEngine(t *testing.T) *engine {
	t.Helper()
	e := &engine{t: t, db: pgtest.FreshDB(t), session: uuid.NewString()}
	e.id = pgtest.Store(t, e.db)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	target := e.db.Config().ConnConfig
	e.sql = newSQLLog(t, net.JoinHostPort(target.Host, strconv.Itoa(int(target.Port))))
	dsn, err := url.Parse(e.db.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	dsn.Host = e.sql.address
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.issuer = "http://" + listener.Addr().String()
	_ = listener.Close() // start takes the address again
	for name, value := range map[string]string{
		"APP_ENV": "development", "ASSETS_DIR": t.TempDir(), "POSTGRES_DSN": dsn.String(), "SEALING_KEY": key.Encode(), "STOREFRONT_SEALING_PUBLIC_KEY": key.Public().Encode(),
		"PREVIEW_ORIGIN": e.issuer, "PREVIEW_DOMAIN": "", "STOREFRONT_ORIGIN": "http://{handle}.example.test", "PUBLIC_SCHEME": "http",
		"ASSETS_BASE_URL": "http://assets.example.test", "ADMIN_ORIGIN": e.issuer, "EDGE_ORIGIN_SECRET": "", "LOG_LEVEL": "error",
		"MERQA_STOREFRONT_HOSTS": "127.0.0.1," + shopHost, "FEEDS_PUBLIC_ORIGIN": "", "MERQA_UGC_HOST": "", "MERQA_STORE_ID": "",
	} {
		t.Setenv(name, value)
	}
	e.exec("INSERT INTO domains(host,kind) VALUES($1,'custom')", shopHost)
	owner := uuid.New()
	e.exec("INSERT INTO users(id,email,name,password_hash,email_verified_at) VALUES($1,'owner@example.test','Owner','x',now())", owner)
	e.exec("INSERT INTO memberships(user_id,role) VALUES($1,'owner')", owner)
	e.exec("INSERT INTO sessions(token_hash,user_id,expires_at) VALUES(sha256($1::bytea),$2,now()+interval '1 day')", e.session, owner)

	e.start(0)
	return e
}

// start runs the store until stop, at the address it has always had. A safety sweep is due every interval;
// zero is the production interval.
func (e *engine) start(interval time.Duration) {
	e.t.Helper()
	ctx, cancel := context.WithCancel(platformdb.ForRole(wake.WithScheduler(context.Background(), wake.New(interval)), "all"))
	a, err := api.NewApp(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := a.Modules().Media.RegisterCleanup(wake.FromContext(ctx), a.ServiceContext.Logger); err != nil {
		e.t.Fatal(err)
	}
	s, err := storefront.NewApp(ctx, "", storefront.Marketing{})
	if err != nil {
		e.t.Fatal(err)
	}
	hosts, err := hostPolicyFromEnv("development")
	if err != nil {
		e.t.Fatal(err)
	}
	console, err := adminFiles(adminDist(e.t))
	if err != nil {
		e.t.Fatal(err)
	}
	hosts.single.confirm = a.Modules().Accounts.ConfirmPassword
	site := byHost(hosts, adminHandler(console, a.Server), storeHandler(s.Server, api.AdminCookieNames()), http.NotFoundHandler(), http.NotFoundHandler())
	server := &http.Server{Handler: routes(ctx, e.db.Ping, site), ReadHeaderTimeout: 5 * time.Second}
	listener, err := net.Listen("tcp", strings.TrimPrefix(e.issuer, "http://"))
	if err != nil {
		e.t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- jobs.Run(ctx, func(func(context.Context) error) { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		e.t.Fatal(err)
	}
	e.stop = sync.OnceFunc(func() {
		_ = server.Close()
		cancel()
		<-done
		s.Close()
		a.ServiceContext.Close()
	})
	e.t.Cleanup(e.stop)
}

func (e *engine) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.db.Exec(context.Background(), query, args...); err != nil {
		e.t.Fatal(query, err)
	}
}

func (e *engine) scalar(into any, query string, args ...any) {
	e.t.Helper()
	if err := e.db.QueryRow(context.Background(), query, args...).Scan(into); err != nil {
		e.t.Fatal(query, err)
	}
}

// request reaches the store's one listener under the given Host.
func (e *engine) request(method, host, path string, header http.Header, body string) (*http.Response, string) {
	e.t.Helper()
	req, err := http.NewRequestWithContext(e.t.Context(), method, e.issuer+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	for name, values := range header {
		req.Header[name] = values
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return res, string(raw)
}

// admin is the owner's browser on the Admin.
func (e *engine) admin(method, path string, in, out any) int {
	e.t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		e.t.Fatal(err)
	}
	header := http.Header{"Content-Type": {"application/json"}, "Cookie": {"merqa_session=" + e.session}, "Origin": {e.issuer}, "Sec-Fetch-Site": {"same-origin"}}
	res, body := e.request(method, "", "/api/v1/"+path, header, string(raw))
	if out != nil {
		if res.StatusCode/100 != 2 {
			e.t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, body)
		}
		if err := json.Unmarshal([]byte(body), &struct{ Data any }{out}); err != nil {
			e.t.Fatal(path, err, body)
		}
	}
	return res.StatusCode
}

// consent is the owner approving an authorization through the consent page's two requests.
func (e *engine) consent(q url.Values) (redirect string) {
	e.t.Helper()
	in := map[string]string{}
	for name := range q {
		in[name] = q.Get(name)
	}
	var preview struct {
		Consent struct {
			ManifestDigest string `json:"manifest_digest"`
		}
	}
	e.admin("POST", "external-apps/authorizations/preview", in, &preview)
	in["manifest_digest"], in["decision"] = preview.Consent.ManifestDigest, "approve"
	var decided struct {
		RedirectTo string `json:"redirect_to"`
	}
	e.admin("POST", "external-apps/authorizations", in, &decided)
	return decided.RedirectTo
}

type appRow struct {
	ID          uuid.UUID `json:"id"`
	Revision    int64     `json:"revision"`
	State       string    `json:"state"`
	Credentials string    `json:"credentials"`
	PurgeAt     *string   `json:"purge_at"`
}

func (e *engine) apps() (rows []appRow) {
	e.t.Helper()
	e.admin("GET", "external-apps", nil, &rows)
	return rows
}

func (e *engine) product(name string) int64 {
	e.t.Helper()
	var created struct{ ID int64 }
	e.admin("POST", "products", map[string]any{"name": name, "idempotency_key": "xa-" + uuid.NewString()}, &created)
	return created.ID
}

// sample is the sample app on loopback, with the owner's browser. Its servers are the only addresses the
// app has, so hits is every request a store makes to it.
type sample struct {
	*externalappstub.App
	t       *testing.T
	client  string
	pages   *httptest.Server
	browser *http.Client
	hits    atomic.Int64
	mu      sync.Mutex
	hooks   []http.Header
}

func startSample(t *testing.T) *sample {
	t.Helper()
	s := &sample{t: t}
	serve := func(w http.ResponseWriter, r *http.Request) { s.Handler().ServeHTTP(w, r) }
	plain := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		if strings.HasPrefix(r.URL.Path, externalappstub.WebhookPath) {
			s.mu.Lock()
			s.hooks = append(s.hooks, r.Header.Clone())
			s.mu.Unlock()
		}
		serve(w, r)
	}))
	s.pages = httptest.NewUnstartedServer(http.HandlerFunc(serve))
	s.client = "http://" + plain.Listener.Addr().String() + externalappstub.MetadataPath
	app, err := externalappstub.New(externalappstub.Config{
		ClientID: s.client, PublicURL: "https://" + s.pages.Listener.Addr().String(), WebhookURL: "http://" + plain.Listener.Addr().String(),
		Name: "Sample app", Handle: "sample_app", Scopes: []string{"products.read", "orders.read"}, Development: true, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	s.App = app
	plain.Start()
	t.Cleanup(plain.Close)
	s.pages.StartTLS()
	t.Cleanup(s.pages.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	s.browser = &http.Client{Jar: jar, Transport: s.pages.Client().Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); app.Run(ctx) }()
	t.Cleanup(func() { stop(); <-done })
	return s
}

// ask starts an authorization in the app and returns what it sends the browser to the store with.
func (s *sample) ask(e *engine, scopes ...string) url.Values {
	s.t.Helper()
	res, err := s.browser.PostForm(s.pages.URL+"/connect", url.Values{"iss": {e.issuer}, "store_id": {e.id.String()}, "scope": scopes})
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	target, err := url.Parse(res.Header.Get("Location"))
	if err != nil || res.StatusCode != http.StatusSeeOther || target.Host != strings.TrimPrefix(e.issuer, "http://") || target.Path != "/oauth/authorize" {
		s.t.Fatalf("connect: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	return target.Query()
}

// back is the browser following the store's redirect into the app.
func (s *sample) back(redirect string) (int, string) {
	s.t.Helper()
	if !strings.HasPrefix(redirect, s.pages.URL+externalappstub.CallbackPath+"?") {
		s.t.Fatalf("redirect to %s", redirect)
	}
	res, err := s.browser.Get(redirect)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

// install walks the whole authorization and returns the app's record of this store.
func (s *sample) install(e *engine, scopes ...string) externalappstub.StoreStatus {
	s.t.Helper()
	if code, body := s.back(e.consent(s.ask(e, scopes...))); code != http.StatusSeeOther {
		s.t.Fatalf("callback: %d %s", code, body)
	}
	got := s.at(e)
	if got.State != externalappstub.StateConnected || got.StoreID != e.id || strings.Join(got.Scopes, " ") != strings.Join(scopes, " ") {
		s.t.Fatalf("installed as %+v", got)
	}
	return got
}

func (s *sample) at(e *engine) externalappstub.StoreStatus {
	s.t.Helper()
	for _, store := range s.Stores() {
		if store.Issuer == e.issuer {
			return store
		}
	}
	s.t.Fatalf("the app does not know %s: %+v", e.issuer, s.Stores())
	return externalappstub.StoreStatus{}
}

func (s *sample) waitEvent(e *engine, kind string, resource int64) externalappstub.EventRecord {
	s.t.Helper()
	for deadline := time.Now().Add(45 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		for _, event := range s.at(e).Events {
			if event.Type == kind && (resource == 0 || event.Resource == resource) && event.ReadBack != "" {
				return event
			}
		}
	}
	s.t.Fatalf("no %s for %d: %+v", kind, resource, s.at(e).Events)
	return externalappstub.EventRecord{}
}

// One store's whole life with an app, on the composed process: consent, exchange, calls inside the scopes,
// a signed event and its read-back, an app metafield, refresh, fewer permissions, reuse and recovery,
// uninstall, installing again over the retained data, and the deadline that deletes it.
func TestExternalAppLifecycle(t *testing.T) {
	ctx := t.Context()
	e, app := startEngine(t), startSample(t)
	first := app.install(e, "products.read", "orders.read")
	mug := e.product("Mug")
	if event := app.waitEvent(e, "product.changed", mug); event.ReadBack != "read: Mug" {
		t.Fatalf("read back %q", event.ReadBack)
	}
	app.mu.Lock()
	signed := app.hooks[0]
	app.mu.Unlock()
	if signed.Get("X-Merqa-Signature") == "" {
		t.Fatalf("an unsigned event: %v", signed)
	}

	if err := app.SaveNote(ctx, first.ID, "product", mug, "", "from the app"); err != nil {
		t.Fatal(err)
	}
	var fields struct{ Values map[string]map[string]string }
	e.admin("GET", "metafields/product/"+strconv.FormatInt(mug, 10), nil, &fields)
	if fields.Values["app_sample_app"]["note"] != "from the app" {
		t.Fatalf("the owner sees %v", fields.Values)
	}
	if err := app.Refresh(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if code, err := app.Get(ctx, first.ID, "/products", nil); code != 200 {
		t.Fatal("the refreshed token", code, err)
	}

	// Fewer permissions take effect on the next call, without a new token.
	if code, err := app.Get(ctx, first.ID, "/orders", nil); code != 200 {
		t.Fatal(code, err)
	}
	row := e.apps()[0]
	if code := e.admin("PUT", "external-apps/"+row.ID.String(), map[string]any{"expected_revision": row.Revision, "scopes": []string{"products.read"}}, nil); code != 200 {
		t.Fatal("reduce", code)
	}
	if code, _ := app.Get(ctx, first.ID, "/orders", nil); code != 403 {
		t.Fatal("a removed permission still answers", code)
	}
	if code, err := app.Get(ctx, first.ID, "/products", nil); code != 200 {
		t.Fatal(code, err)
	}

	// Reuse ends the whole token family but keeps the installation; authorizing again restores it.
	if err := app.SimulateReuse(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if row = e.apps()[0]; row.State != "installed" || row.Credentials != "reauthorization_required" {
		t.Fatalf("after reuse: %+v", row)
	}
	if code, err := app.Get(ctx, first.ID, "/products", nil); err == nil {
		t.Fatal("a revoked family still reads", code)
	}
	if again := app.install(e, "products.read"); again.InstallationID != first.InstallationID || again.Webhook != first.Webhook {
		t.Fatalf("recovery made another installation: %+v", again)
	}
	if row = e.apps()[0]; row.Credentials != "active" {
		t.Fatalf("after recovery: %+v", row)
	}

	uninstall := func(data string) {
		t.Helper()
		row := e.apps()[0]
		if code := e.admin("POST", "external-apps/"+row.ID.String()+"/uninstall", map[string]any{"expected_revision": row.Revision, "data": data}, nil); code != 200 {
			t.Fatal("uninstall", code)
		}
		if code, err := app.Get(ctx, first.ID, "/identity", nil); !errors.Is(err, externalappstub.ErrReauthorize) {
			t.Fatal("an uninstalled app's token", code, err)
		}
	}
	uninstall("retain")
	app.waitEvent(e, "app.uninstalled", 0)
	notices := 0
	for _, event := range app.at(e).Events {
		if event.Type == "app.uninstalled" {
			notices++
		}
	}
	if notices != 1 {
		t.Fatalf("%d uninstall notices", notices)
	}

	// Installed again: the retained note is the app's again and the old subscription is not.
	second := app.install(e, "products.read")
	if second.InstallationID == first.InstallationID || second.Webhook == first.Webhook {
		t.Fatalf("installed again as %+v", second)
	}
	if note, err := app.Note(ctx, second.ID, "product", mug); err != nil || note != "from the app" {
		t.Fatal("the retained note", note, err)
	}

	// Nobody opens the Admin after this. The store restarts once the 30 days are over and the next
	// maintenance run, at most six hours apart, deletes what the app left.
	uninstall("retain")
	e.stop()
	var left int
	const values = "SELECT count(*) FROM commerce.native_metafield_documents WHERE values_json ? 'app_sample_app'"
	if e.scalar(&left, values); left != 1 {
		t.Fatalf("%d documents hold the app's note before the deadline", left)
	}
	e.start(0)
	time.Sleep(time.Second)
	if e.scalar(&left, values); left != 1 {
		t.Fatal("retained data was deleted before its deadline")
	}
	e.stop()
	e.exec("UPDATE external_apps SET installed_at=installed_at-interval '31 days', uninstalled_at=uninstalled_at-interval '31 days', purge_at=purge_at-interval '31 days'")
	e.start(0)
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var installs int
		e.scalar(&left, values)
		e.scalar(&installs, "SELECT count(*) FROM external_apps")
		if left == 0 && installs == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d documents and %d installations outlived the deadline", left, installs)
		}
	}
}
