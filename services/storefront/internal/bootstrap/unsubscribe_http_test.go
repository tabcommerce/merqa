package bootstrap

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/reviewtoken"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/modules/unsubscribe"
	"tabcommerce.io/storefront/internal/svc"
)

type oneClickRouter struct {
	router http.Handler
	pool   *pgxpool.Pool
}

// productionRouter is the Storefront as it runs in production (APP_ENV=production).
func productionRouter(t *testing.T, pool *pgxpool.Pool, key *sealedbox.PrivateKey) oneClickRouter {
	t.Helper()
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "production", AssetsBaseURL: "https://assets.test", PreviewDomain: "preview.test", AdminOrigin: "https://admin.test", Secure: true},
		DB: pool, SealingKey: key, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return oneClickRouter{router: NewRouter(sc, NewModules(sc)), pool: pool}
}

// publish writes Jobs' key directory as Jobs does on every sweep.
func publish(t *testing.T, pool *pgxpool.Pool, jobs *sealedbox.PrivateKey) {
	t.Helper()
	public := jobs.Public()
	if _, err := pool.Exec(context.Background(), `INSERT INTO sealing_key_directory(service,public_keys) VALUES('jobs',$1)
		ON CONFLICT (service) DO UPDATE SET public_keys=excluded.public_keys`, public[:]); err != nil {
		t.Fatal(err)
	}
}

// edge sends a request to one of the store's hosts, as a mailbox provider does.
func (o oneClickRouter) edge(method string, _ uuid.UUID, host, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://"+host+path, strings.NewReader(body))
	r.RemoteAddr = "203.0.113.9:40000"
	r.Header.Set("User-Agent", "GoogleOneClick/1.0")
	if body != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	o.router.ServeHTTP(w, r)
	return w
}

type recorded struct {
	kind, state string
	sealed      []byte
}

func (o oneClickRouter) rows(t *testing.T, store uuid.UUID) []recorded {
	t.Helper()
	rows, err := o.pool.Query(context.Background(), `SELECT kind, state, sealed FROM oneclick_unsubscribes ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []recorded
	for rows.Next() {
		var r recorded
		if err := rows.Scan(&r.kind, &r.state, &r.sealed); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// pausedProtectedStore is a store that is paused and password protected, served on a custom domain and on a
// host that redirects to it, with review settings.
func pausedProtectedStore(t *testing.T, pool *pgxpool.Pool, key *sealedbox.PrivateKey, reviewKey []byte) (uuid.UUID, string, string) {
	t.Helper()
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	primary, alias := "www.kaffee-"+suffix+".test", "alias-"+suffix+".test"
	store := pgtest.Store(t, pool)
	if _, err := pool.Exec(ctx, "UPDATE stores SET name='Kaffee', password_enabled=true, password='let me in', edge_paused=true, billing_paused=true"); err != nil {
		t.Fatal(err)
	}
	sealedKey, _ := key.Public().Seal(reviewKey)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO domains (host, kind, is_primary) VALUES ($1, 'custom', true), ($2, 'custom', false)`, []any{primary, alias}},
		{`INSERT INTO review_settings (admin_key, storefront_key) VALUES ($1, $1)`, []any{sealedKey}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	return store, primary, alias
}

type fixture struct {
	o              oneClickRouter
	store          uuid.UUID
	primary, alias string
	key, jobs      *sealedbox.PrivateKey
	reviewKey      []byte
}

func oneClickFixture(t *testing.T) *fixture {
	t.Helper()
	// Its own database: the key directory is one row for the whole platform.
	pool := pgtest.IsolatedPool(t)
	key, _ := sealedbox.GenerateKey()
	jobs, _ := sealedbox.GenerateKey()
	f := &fixture{key: key, jobs: jobs, reviewKey: []byte(strings.Repeat("k", 32))}
	f.store, f.primary, f.alias = pausedProtectedStore(t, pool, key, f.reviewKey)
	publish(t, pool, jobs)
	f.o = productionRouter(t, pool, key)
	return f
}

const oneClick = "List-Unsubscribe=One-Click"

// notifications.md "One-click unsubscribe", through the edge guard of the central Storefront on PostgreSQL: a
// paused, password-protected store records the POST on its custom domain and on a host that redirects to it,
// before the 200, sealed for the key Jobs published; a repeat is one row; URLs
// the platform did not issue (a purchase token, a made-up token, the newsletter kind, which has no one-click) are
// 404 or refused by the guard and record nothing; GET and HEAD only redirect; PUT is 405; an unknown host is the
// guard's 503 store_unavailable (Edge would already answer 404 unknown_host).
func TestOneClickUnsubscribeThroughRouter(t *testing.T) {
	f := oneClickFixture(t)
	o := f.o
	token, _ := reviewtoken.IssueUnsubscribe(f.reviewKey, f.store.String(), 1042, strings.Repeat("c", 64))
	if w := o.edge("POST", f.store, f.primary, "/__merqa/unsubscribe/reviews/"+token, oneClick); w.Code != http.StatusOK || w.Body.String() != "You are unsubscribed.\n" {
		t.Fatalf("custom domain: %d %q", w.Code, w.Body.String())
	}
	rows := o.rows(t, f.store)
	if len(rows) != 1 || rows[0].kind != "reviews" || rows[0].state != "pending" {
		t.Fatalf("rows after the 200: %+v", rows)
	}
	raw, err := f.jobs.Open(rows[0].sealed)
	var request notifications.UnsubscribeRequest
	if err != nil || json.Unmarshal(raw, &request) != nil || request.Order != 1042 || request.Binding != strings.Repeat("c", 64) {
		t.Fatalf("sealed request %+v (%v)", request, err)
	}
	if w := o.edge("POST", f.store, f.primary, "/__merqa/unsubscribe/reviews/"+token, oneClick); w.Code != http.StatusOK || len(o.rows(t, f.store)) != 1 {
		t.Fatalf("repeated POST: %d, %d rows", w.Code, len(o.rows(t, f.store)))
	}
	second, _ := reviewtoken.IssueUnsubscribe(f.reviewKey, f.store.String(), 1043, strings.Repeat("d", 64))
	if w := o.edge("POST", f.store, f.alias, "/__merqa/unsubscribe/reviews/"+second, oneClick); w.Code != http.StatusOK || w.Header().Get("Location") != "" {
		t.Fatalf("redirecting host: %d %v", w.Code, w.Header())
	}
	if rows := o.rows(t, f.store); len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	purchase, _ := reviewtoken.Issue(f.reviewKey, reviewtoken.Claims{Store: f.store.String(), Order: 1042, Binding: strings.Repeat("c", 64), Expires: time.Now().Add(time.Hour).Unix()})
	for name, path := range map[string]string{
		"purchase token": "/__merqa/unsubscribe/reviews/" + purchase,
		"made-up token":  "/__merqa/unsubscribe/reviews/MadeUpButWellFormed_0123456789",
	} {
		if w := o.edge("POST", f.store, f.primary, path, oneClick); w.Code != http.StatusNotFound {
			t.Fatalf("%s: %d %q", name, w.Code, w.Body.String())
		}
	}
	// The newsletter kind has no one-click route.
	if w := o.edge("POST", f.store, f.primary, "/__merqa/unsubscribe/newsletter/"+strings.Repeat("d2", 32), oneClick); w.Code != http.StatusNotFound {
		t.Fatalf("newsletter: %d", w.Code)
	}
	if w := o.edge("GET", f.store, f.primary, "/__merqa/unsubscribe/reviews/"+token, ""); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/reviews/#unsubscribe="+token {
		t.Fatalf("GET: %d %v", w.Code, w.Header())
	}
	if w := o.edge("HEAD", f.store, f.primary, "/__merqa/unsubscribe/reviews/"+second, ""); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/reviews/#unsubscribe="+second {
		t.Fatalf("HEAD: %d %v", w.Code, w.Header())
	}
	if w := o.edge("PUT", f.store, f.primary, "/__merqa/unsubscribe/reviews/"+token, oneClick); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT: %d", w.Code)
	}
	if w := o.edge("POST", f.store, "unknown-oneclick.test", "/__merqa/unsubscribe/reviews/"+token, oneClick); w.Code != http.StatusNotFound {
		t.Fatalf("unknown host: %d %q", w.Code, w.Body.String())
	}
	if n := len(o.rows(t, f.store)); n != 2 {
		t.Fatalf("%d rows", n)
	}
}

// A repeat click finds the token's request whatever its state (a failed one is still tried hourly, a refused one
// would get the same refusal): 200 with no new row; a store at its cap of requests holding a credential answers 503
// for a new request, never 200, and still 200 for one already recorded.
func TestOneClickRepeatAndCap(t *testing.T) {
	f := oneClickFixture(t)
	o := f.o
	ctx := context.Background()
	token, _ := reviewtoken.IssueUnsubscribe(f.reviewKey, f.store.String(), 7, strings.Repeat("a", 64))
	path := "/__merqa/unsubscribe/reviews/" + token
	for _, state := range []string{"pending", "failed", "done", "refused"} {
		if _, err := o.pool.Exec(ctx, `DELETE FROM oneclick_unsubscribes`); err != nil {
			t.Fatal(err)
		}
		if w := o.edge("POST", f.store, f.primary, path, oneClick); w.Code != http.StatusOK {
			t.Fatalf("first click: %d", w.Code)
		}
		finished := "NULL"
		if state == "done" || state == "refused" {
			finished = "now()"
		}
		if _, err := o.pool.Exec(ctx, `UPDATE oneclick_unsubscribes SET state=$1, finished_at=`+finished, state); err != nil {
			t.Fatal(err)
		}
		if w := o.edge("POST", f.store, f.primary, path, oneClick); w.Code != http.StatusOK {
			t.Fatalf("click after %s: %d", state, w.Code)
		}
		if rows := o.rows(t, f.store); len(rows) != 1 || rows[0].state != state {
			t.Fatalf("after %s: %+v", state, rows)
		}
	}
	if _, err := o.pool.Exec(ctx, `INSERT INTO oneclick_unsubscribes(kind,token_hash,sealed)
		SELECT 'reviews',sha256(i::text::bytea),'\x' FROM generate_series(1,$1::int) i`, unsubscribe.Cap); err != nil {
		t.Fatal(err)
	}
	other, _ := reviewtoken.IssueUnsubscribe(f.reviewKey, f.store.String(), 8, strings.Repeat("b", 64))
	w := o.edge("POST", f.store, f.primary, "/__merqa/unsubscribe/reviews/"+other, oneClick)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("at the cap: %d %q", w.Code, w.Body.String())
	}
	// A request already recorded (its last state was refused) is still 200 at the cap.
	if w := o.edge("POST", f.store, f.primary, path, oneClick); w.Code != http.StatusOK {
		t.Fatalf("recorded request at the cap: %d", w.Code)
	}
}

// The database's Record never answers "nothing inserted, nothing present": twenty concurrent clicks of one token,
// racing past the presence check, give one Inserted and the rest Present (an insert that conflicts found the row,
// which is unique whatever its state), and one row; so Accept needs no retry.
func TestConcurrentClicksAreOneRow(t *testing.T) {
	f := oneClickFixture(t)
	record := oneClickDeps(&svc.ServiceContext{DB: f.o.pool, Now: time.Now}, nil).Record
	hash := unsubscribe.TokenHash("tok-concurrent-aaaaaaaaa")
	results := make([]unsubscribe.Recording, 20)
	errs := make([]error, len(results))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			<-start
			results[i], errs[i] = record(context.Background(), f.store, hash, []byte(strings.Repeat("s", 48)), unsubscribe.Cap)
		})
	}
	close(start)
	wg.Wait()
	inserted := 0
	for i, r := range results {
		switch {
		case errs[i] != nil:
			t.Fatal(errs[i])
		case r.Inserted:
			inserted++
		case !r.Present:
			t.Fatalf("click %d: nothing inserted and nothing present: %+v", i, r)
		}
	}
	if rows := f.o.rows(t, f.store); inserted != 1 || len(rows) != 1 {
		t.Fatalf("%d inserted, %d rows", inserted, len(rows))
	}
}

// Without Jobs' keys nothing is recorded: the POST is 503 with Retry-After and /healthz/oneclick is 503
// keys_missing; the storefront keeps serving. Once Jobs publishes, the next POST a few seconds later is recorded.
func TestOneClickUnrecordedIsServiceUnavailable(t *testing.T) {
	f := oneClickFixture(t)
	o := f.o
	ctx := context.Background()
	token, _ := reviewtoken.IssueUnsubscribe(f.reviewKey, f.store.String(), 9, strings.Repeat("f", 64))
	health := func() (int, string) {
		r := httptest.NewRequest("GET", "https://origin.example/healthz/oneclick", nil)
		w := httptest.NewRecorder()
		o.router.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if code, _ := health(); code != http.StatusOK {
		t.Fatalf("health with keys: %d", code)
	}
	if _, err := o.pool.Exec(ctx, `DELETE FROM sealing_key_directory`); err != nil {
		t.Fatal(err)
	}
	// A fresh router: the directory is read at most once a minute after a good read.
	o = productionRouter(t, o.pool, f.key)
	if w := o.edge("POST", f.store, f.primary, "/__merqa/unsubscribe/reviews/"+token, oneClick); w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || strings.Contains(w.Body.String(), "unsubscribed") {
		t.Fatalf("no directory: %d %q", w.Code, w.Body.String())
	}
	if code, body := health(); code != http.StatusServiceUnavailable || body != "keys_missing\n" {
		t.Fatalf("health without keys: %d %q", code, body)
	}
	if n := len(o.rows(t, f.store)); n != 0 {
		t.Fatalf("%d rows", n)
	}
	publish(t, o.pool, f.jobs)
	time.Sleep(5100 * time.Millisecond)
	if w := o.edge("POST", f.store, f.primary, "/__merqa/unsubscribe/reviews/"+token, oneClick); w.Code != http.StatusOK || len(o.rows(t, f.store)) != 1 {
		t.Fatalf("after Jobs published: %d, %d rows", w.Code, len(o.rows(t, f.store)))
	}
}
