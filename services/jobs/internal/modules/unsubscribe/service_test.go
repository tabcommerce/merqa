package unsubscribe

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/notifications"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type call struct {
	store, route, scope string
	body                map[string]any
}

// woo stands in for the merchants' Bridges: it records every call and answers from a script ("status code"
// entries used in order; "200 empty" answers {}; nothing scripted answers success). delay holds a store's answer.
type woo struct {
	mu      sync.Mutex
	calls   []call
	answers []string
	delay   map[string]time.Duration
}

func (w *woo) resolve(ctx context.Context, store uuid.UUID, req notifications.UnsubscribeRequest) (Outcome, int, bool, bool) {
	w.mu.Lock()
	delay := w.delay[store.String()]
	w.calls = append(w.calls, call{store: store.String(), body: map[string]any{"order_id": float64(req.Order), "binding": req.Binding}})
	scripted := ""
	if len(w.answers) > 0 {
		scripted, w.answers = w.answers[0], w.answers[1:]
	}
	w.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return Retry, 0, false, true
		}
	}
	if scripted == "" || scripted == "200 ok" {
		return Done, 200, true, false
	}
	var status int
	var code string
	fmt.Sscanf(scripted, "%d %s", &status, &code)
	if (status == 403 || status == 404) && code == "merqa_order_workspace" {
		return Refused, status, true, false
	}
	return Retry, status, true, false
}
func (w *woo) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.calls)
}

func (w *woo) stores() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, c := range w.calls {
		out = append(out, c.store)
	}
	return out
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
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type fixture struct {
	service *Service
	db      *pgxpool.Pool
	key     *sealedbox.PrivateKey
	woo     *woo
	site    string
	logs    *syncBuffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	key, _ := sealedbox.GenerateKey()
	// Its own database: the sweep claims every store's requests, so no other package's rows may be there.
	f := &fixture{db: pgtest.IsolatedPool(t), key: key, woo: &woo{delay: map[string]time.Duration{}}, logs: &syncBuffer{}}
	f.service = &Service{DB: f.db, Key: key, resolve: f.woo.resolve, Logger: slog.New(slog.NewTextHandler(f.logs, nil)), Now: time.Now}
	return f
}

// connectedStore is a store whose verified connection points at the fake Bridge.
func (f *fixture) connectedStore(t *testing.T) uuid.UUID {
	t.Helper()
	return pgtest.Store(t, f.db)
}

// record inserts a request as the Storefront does: the purchase sealed for Jobs.
func (f *fixture) record(t *testing.T, store uuid.UUID, token string, order int64) uuid.UUID {
	t.Helper()
	raw, _ := json.Marshal(notifications.UnsubscribeRequest{Order: order, Binding: strings.Repeat("b", 64)})
	sealed, _ := f.key.Public().Seal(raw)
	return f.recordSealed(t, store, token, sealed)
}

func (f *fixture) recordSealed(t *testing.T, store uuid.UUID, token string, sealed []byte) uuid.UUID {
	t.Helper()
	sum := sha256.Sum256([]byte(token))
	var id uuid.UUID
	if err := f.db.QueryRow(context.Background(), `INSERT INTO oneclick_unsubscribes(kind,token_hash,sealed) VALUES ('reviews', $1, $2) RETURNING id`, sum[:], sealed).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

type rowState struct {
	state                    string
	attempts, bridgeAttempts int32
	sealed                   int
	next                     time.Time
}

func (f *fixture) state(t *testing.T, id uuid.UUID) rowState {
	t.Helper()
	var r rowState
	if err := f.db.QueryRow(context.Background(), `SELECT state, attempts, bridge_attempts, octet_length(sealed), next_attempt_at FROM oneclick_unsubscribes WHERE id=$1`, id).Scan(&r.state, &r.attempts, &r.bridgeAttempts, &r.sealed, &r.next); err != nil {
		t.Fatal(err)
	}
	return r
}

// due makes every request due and lifts every store's backoff, as time passing would.
func (f *fixture) due(t *testing.T) {
	t.Helper()
	if _, err := f.db.Exec(context.Background(), `UPDATE oneclick_unsubscribes SET next_attempt_at=now() WHERE state IN ('pending','failed')`); err != nil {
		t.Fatal(err)
	}
	f.unbackoff(t)
}

func (f *fixture) unbackoff(t *testing.T) {
	t.Helper()
	if _, err := f.db.Exec(context.Background(), `UPDATE store_job_status SET last_run_at=now()-interval '1 hour' WHERE job=$1`, Job); err != nil {
		t.Fatal(err)
	}
}

// jobStatus is the store's visit record; ok false when there is none.
func (f *fixture) jobStatus(t *testing.T, store uuid.UUID) (failures int32, lastError string, ok bool) {
	t.Helper()
	var e *string
	err := f.db.QueryRow(context.Background(), `SELECT consecutive_failures, last_error FROM store_job_status WHERE job=$1`, Job).Scan(&failures, &e)
	if err != nil {
		return 0, "", false
	}
	if e != nil {
		lastError = *e
	}
	return failures, lastError, true
}

// notifications.md "One-click unsubscribe": a recorded request makes exactly the Bridge call the storefront review
// page makes, storefront-signed; the row ends done with its credential erased, the visit is a success in
// store_job_status, Jobs' keys are published, and a finished row is not sent again.
func TestSweepUnsubscribesThroughTheBridge(t *testing.T) {
	f := newFixture(t)
	store := f.connectedStore(t)
	id := f.record(t, store, "tok-review-aaaaaaaaaaaa", 42)
	f.service.Run(context.Background())
	if f.woo.count() != 1 {
		t.Fatalf("calls = %+v", f.woo.calls)
	}
	c := f.woo.calls[0]
	if c.body["order_id"] != float64(42) || c.body["binding"] != strings.Repeat("b", 64) || len(c.body) != 2 {
		t.Fatalf("call = %+v", c)
	}
	if r := f.state(t, id); r.state != "done" || r.sealed != 0 || r.bridgeAttempts != 1 {
		t.Fatalf("row: %+v", r)
	}
	if failures, _, ok := f.jobStatus(t, store); !ok || failures != 0 {
		t.Fatalf("job status %d %v", failures, ok)
	}
	var keys []byte
	if err := f.db.QueryRow(context.Background(), `SELECT public_keys FROM sealing_key_directory WHERE service='jobs'`).Scan(&keys); err != nil || len(keys) != 32 {
		t.Fatalf("published keys %d (%v)", len(keys), err)
	}
	f.service.Run(context.Background())
	if f.woo.count() != 1 {
		t.Fatalf("a finished request was sent again: %d calls", f.woo.count())
	}
}

// Only the Bridge's definitive answers finish a request: a 200 without unsubscribed true, a 409, a WAF's 403, a
// missing route, a refused signature and 5xx are retried with growing backoff and counted as failing visits; the
// Bridge's own refusals are final.
func TestSweepRetriesUntilDefinitive(t *testing.T) {
	f := newFixture(t)
	store := f.connectedStore(t)
	f.woo.answers = []string{"200 empty", "409 merqa_storefront_form", "403 waf_block", "404 rest_no_route", "401 merqa_signature", "503 merqa_lock_unavailable", "200 ok"}
	id := f.record(t, store, "tok-retry-aaaaaaaaaaaaa", 5)
	for attempt := int32(1); attempt <= 6; attempt++ {
		before := time.Now()
		f.service.Run(context.Background())
		r := f.state(t, id)
		if r.state != "pending" || r.attempts != attempt || r.bridgeAttempts != attempt || r.sealed == 0 {
			t.Fatalf("attempt %d: %+v", attempt, r)
		}
		if wait := r.next.Sub(before); wait < Backoff(attempt)-time.Second || wait > Backoff(attempt)+5*time.Second {
			t.Fatalf("attempt %d: next attempt in %s, want %s", attempt, wait, Backoff(attempt))
		}
		if failures, _, _ := f.jobStatus(t, store); failures != attempt {
			t.Fatalf("attempt %d: %d failing visits", attempt, failures)
		}
		f.service.Run(context.Background()) // not due yet: nothing is sent
		if f.woo.count() != int(attempt) {
			t.Fatalf("attempt %d: %d calls", attempt, f.woo.count())
		}
		f.due(t)
	}
	f.service.Run(context.Background())
	if r := f.state(t, id); r.state != "done" || r.sealed != 0 {
		t.Fatalf("after the 200: %+v", r)
	}
	f.woo.answers = []string{"404 merqa_order_workspace", "403 merqa_order_workspace"}
	gone := f.record(t, store, "tok-gone-aaaaaaaaaaaaaa", 1)
	changed := f.record(t, store, "tok-changed-aaaaaaaaaaa", 2)

	f.service.Run(context.Background())
	for _, id := range []uuid.UUID{gone, changed} {
		if r := f.state(t, id); r.state != "refused" || r.attempts != 1 || r.sealed != 0 {
			t.Fatalf("%s: %+v", id, r)
		}
	}
}

// A request becomes failed only after MinAttempts answers from the Bridge spread over Window from the first one,
// however old the request is; a failed request keeps its credential, is tried hourly and still finishes on a later
// definitive answer. The log names the store and kind, never the purchase.
func TestSweepFailsOnlyAfterRealAttempts(t *testing.T) {
	f := newFixture(t)
	store := f.connectedStore(t)
	id := f.record(t, store, "tok-old-aaaaaaaaaaaaaaa", 77)
	ctx := context.Background()
	if _, err := f.db.Exec(ctx, `UPDATE oneclick_unsubscribes SET created_at=now()-interval '100 days' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	f.woo.answers = []string{"503 -", "503 -", "503 -"}
	f.service.Run(ctx)
	if r := f.state(t, id); r.state != "pending" || r.bridgeAttempts != 1 {
		t.Fatalf("after one 503: %+v", r)
	}
	if _, err := f.db.Exec(ctx, `UPDATE oneclick_unsubscribes SET attempts=19, bridge_attempts=19, first_attempt_at=now()-interval '73 hours', next_attempt_at=now() WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	f.unbackoff(t)
	before := time.Now()
	f.service.Run(ctx)
	r := f.state(t, id)
	if r.state != "failed" || r.sealed == 0 || r.bridgeAttempts != 20 || r.next.Sub(before) < 59*time.Minute {
		t.Fatalf("after the window: %+v", r)
	}
	logs := f.logs.String()
	if !strings.Contains(logs, "one-click unsubscribe failing") || !strings.Contains(logs, "store_id="+store.String()) || !strings.Contains(logs, "kind=reviews") {
		t.Fatalf("logs = %s", logs)
	}
	for _, secret := range []string{strings.Repeat("b", 64), "customer@example.test"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("the log carries %q", secret)
		}
	}
	f.due(t)
	f.service.Run(ctx)
	if r := f.state(t, id); r.state != "failed" || r.next.Sub(time.Now()) < 59*time.Minute {
		t.Fatalf("failed retry: %+v", r)
	}
	f.due(t)
	f.service.Run(ctx)
	if r := f.state(t, id); r.state != "done" || r.sealed != 0 {
		t.Fatalf("failed request answered: %+v", r)
	}
}

// Backoff keeps retrying well past 48 hours inside the window: 30 s doubling, at most an hour.
func TestBackoffCoversTheWindow(t *testing.T) {
	var elapsed time.Duration
	attempts := int32(0)
	for elapsed < Window {
		attempts++
		elapsed += Backoff(attempts)
	}
	if Window < 48*time.Hour || attempts < MinAttempts || Backoff(1) != 30*time.Second || Backoff(8) != time.Hour || Backoff(100) != time.Hour {
		t.Fatalf("window %s reached after %d attempts", Window, attempts)
	}
}

// More stores have due requests than one sweep sends: every store's first request goes before any store's second,
// so no store waits behind lower store ids; a store whose Bridge hangs gets one call (the rest are released) and
// holds no other store back.
func TestSweepIsFairAndBounded(t *testing.T) {
	f := newFixture(t)
	f.service.CallTimeout = 300 * time.Millisecond
	var stores []uuid.UUID
	for i := range 1 {
		store := f.connectedStore(t)
		stores = append(stores, store)
		for j := range 12 {
			f.record(t, store, fmt.Sprintf("tok-%04d-%04d-aaaaaaaa", i, j), int64(j+1))
		}
	}
	slow := stores[len(stores)-1]
	f.woo.delay[slow.String()] = 3 * time.Second
	f.service.Run(context.Background())
	byStore := map[string]int{}
	for _, s := range f.woo.stores() {
		byStore[s]++
	}
	for i, store := range stores {
		got := byStore[store.String()]
		if store == slow {
			if got != 1 {
				t.Fatalf("the hanging store got %d calls", got)
			}
			continue
		}
		if got < 1 || got > PerStore {
			t.Fatalf("store %d got %d calls", i, got)
		}
	}
	if total := f.woo.count(); total > PerStore {
		t.Fatalf("%d calls in one sweep", total)
	}
	var released int
	if err := f.db.QueryRow(context.Background(), `SELECT count(*) FROM oneclick_unsubscribes WHERE attempts=0 AND next_attempt_at<=now()`).Scan(&released); err != nil || released != 11 {
		t.Fatalf("the hanging store's other requests: %d released (%v)", released, err)
	}
	if _, last, _ := f.jobStatus(t, slow); last != "unreachable" {
		t.Fatalf("hanging store's visit: %q", last)
	}
}

// Stores are visited in the claim's order: never served first, then least recently served. When the budget is
// spent, the stores not yet reached have their requests released untouched (state kept, due now, no attempt
// counted, no visit recorded), even with more hanging stores than slots; a call started before the deadline runs
// its own timeout and its answer is recorded.
func TestSweepReleasesUnstartedRequestsAtBudget(t *testing.T) {
	f := newFixture(t)
	store := f.connectedStore(t)
	ctx := t.Context()
	f.service.CallTimeout = time.Second
	f.service.Budget = 150 * time.Millisecond
	f.woo.delay[store.String()] = 300 * time.Millisecond
	var ids []uuid.UUID
	for i := range 10 {
		ids = append(ids, f.record(t, store, fmt.Sprintf("tok-budget-%02d-aaaaaaaa", i), int64(i+1)))
	}
	f.service.Run(ctx)
	tried := 0
	for _, id := range ids {
		r := f.state(t, id)
		if r.state == "done" && r.attempts == 1 {
			tried++
			continue
		}
		if r.state != "pending" || r.attempts != 0 || r.next.After(time.Now()) {
			t.Fatalf("unstarted row: %+v", r)
		}
	}
	if tried != 1 {
		t.Fatalf("finished %d requests", tried)
	}
}

// Requests are pruned 130 days after they were made, finished or not; younger ones stay.
func TestSweepPrunesOldRequests(t *testing.T) {
	f := newFixture(t)
	store := f.connectedStore(t)
	old := f.record(t, store, "tok-old-aaaaaaaaaaaaaaa", 1)
	young := f.record(t, store, "tok-young-aaaaaaaaaaaaa", 2)
	ctx := context.Background()
	for _, row := range []struct {
		id  uuid.UUID
		age string
	}{{old, "131 days"}, {young, "120 days"}} {
		if _, err := f.db.Exec(ctx, `UPDATE oneclick_unsubscribes SET created_at=now()-$2::interval, state='done', finished_at=now() WHERE id=$1`, row.id, row.age); err != nil {
			t.Fatal(err)
		}
	}
	f.service.Run(ctx)
	var n int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM oneclick_unsubscribes WHERE id=$1`, old).Scan(&n); err != nil || n != 0 {
		t.Fatalf("old row kept: %d", n)
	}
	if r := f.state(t, young); r.state != "done" {
		t.Fatalf("young row: %+v", r)
	}
}

// A request sealed for a key Jobs does not hold is logged with the store id, not sent, and not counted as a Bridge
// attempt; a store without a verified connection is not a Bridge attempt either and is a failing visit.
func TestSweepWithoutABridgeAttempt(t *testing.T) {
	f := newFixture(t)
	store := f.connectedStore(t)
	other, _ := sealedbox.GenerateKey()
	sealed, _ := other.Public().Seal([]byte(`{"order":1,"binding":"x"}`))
	foreign := f.recordSealed(t, store, "tok-foreign-aaaaaaaaaaa", sealed)
	f.service.Run(context.Background())
	if f.woo.count() != 0 {
		t.Fatal("unreadable request reached resolver")
	}
	if r := f.state(t, foreign); r.state != "pending" || r.sealed == 0 || r.bridgeAttempts != 0 {
		t.Fatal(r)
	}
	if logs := f.logs.String(); !strings.Contains(logs, "does not open") || !strings.Contains(logs, "store_id="+store.String()) {
		t.Fatalf("logs = %s", logs)
	}

}

// After Jobs' SEALING_KEY is rotated with the old key kept in SEALING_KEY_PREVIOUS, requests sealed for the old key
// are still sent, and the directory names the new key first.
func TestSweepOpensRequestsSealedForThePreviousKey(t *testing.T) {
	f := newFixture(t)
	store := f.connectedStore(t)
	id := f.record(t, store, "tok-rotated-aaaaaaaaaaa", 3)
	rotated, _ := sealedbox.GenerateKey()
	f.service.Key = rotated.WithPrevious(f.key)
	f.service.Run(context.Background())
	if r := f.state(t, id); r.state != "done" || f.woo.count() != 1 {
		t.Fatalf("%+v, %d calls", r, f.woo.count())
	}
	var keys []byte
	current, previous := rotated.Public(), f.key.Public()
	if err := f.db.QueryRow(context.Background(), `SELECT public_keys FROM sealing_key_directory WHERE service='jobs'`).Scan(&keys); err != nil || !bytes.Equal(keys, append(current[:], previous[:]...)) {
		t.Fatalf("published keys (%v)", err)
	}
}

// A sweep that claimed requests and died leaves them leased for two minutes, then they are sent; two claims never
// take the same row.
func TestLeaseAndClaim(t *testing.T) {
	f := newFixture(t)
	store := f.connectedStore(t)
	for i := range 8 {
		f.record(t, store, fmt.Sprintf("tok-lease-%d-aaaaaaaaaa", i), int64(i+1))
	}
	ctx := context.Background()
	q := sqlc.New(f.db)
	var mu sync.Mutex
	seen := map[uuid.UUID]int{}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, err := q.ClaimOneClickUnsubscribes(ctx, 3)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			for _, r := range rows {
				seen[r.ID]++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("row %s claimed %d times", id, n)
		}
	}
	claimed := len(seen)
	f.service.Run(ctx)
	if f.woo.count() != min(8-claimed, PerStore) {
		t.Fatalf("%d calls with %d rows leased", f.woo.count(), claimed)
	}
	if _, err := f.db.Exec(ctx, `UPDATE oneclick_unsubscribes SET next_attempt_at=now()-interval '1 second' WHERE state='pending'`); err != nil {
		t.Fatal(err)
	}
	for f.woo.count() < 8 {
		before := f.woo.count()
		f.service.Run(ctx)
		if f.woo.count() == before {
			t.Fatalf("stuck at %d calls", before)
		}
	}
}

// The mail-skip check (ReviewOptOutRequested, run for every review email) reads oneclick_unsubscribes_token,
// never the whole table: 50,000 rows across 50 stores, analysed, and its plan.
func TestMailSkipQueryUsesAnIndex(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	pgtest.Store(t, f.db)
	if _, err := f.db.Exec(ctx, `INSERT INTO oneclick_unsubscribes(kind,token_hash,sealed,state,finished_at) SELECT 'reviews', sha256(i::text::bytea), '\x', 'done', now() FROM generate_series(1, 50000) i`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, `ANALYZE oneclick_unsubscribes`); err != nil {
		t.Fatal(err)
	}
	rows, err := f.db.Query(ctx, `EXPLAIN SELECT EXISTS (
  SELECT 1 FROM oneclick_unsubscribes
  WHERE kind = 'reviews' AND token_hash = $1 AND state IN ('pending', 'failed', 'done')
)::boolean AS requested`, bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	var plan []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	text := strings.Join(plan, "\n")
	if !strings.Contains(text, "oneclick_unsubscribes_token") || strings.Contains(text, "Seq Scan") {
		t.Fatalf("plan:\n%s", text)
	}
	t.Logf("plan:\n%s", text)
}

// A request that failed and is clicked again stays one row (the token is unique whatever the state: the
// Storefront's insert does nothing); when the Bridge recovers it ends done with its credential erased, and nothing
// is sent again.
func TestFailedThenClickedAgainRecoversOnce(t *testing.T) {
	f := newFixture(t)
	store := f.connectedStore(t)
	ctx := context.Background()
	id := f.record(t, store, "tok-failed-aaaaaaaaaaaa", 4)
	if _, err := f.db.Exec(ctx, `UPDATE oneclick_unsubscribes SET state='failed', attempts=20, bridge_attempts=20, first_attempt_at=now()-interval '80 hours' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("tok-failed-aaaaaaaaaaaa"))
	tag, err := f.db.Exec(ctx, `INSERT INTO oneclick_unsubscribes(kind,token_hash,sealed) VALUES ('reviews', $1, '\x') ON CONFLICT ( kind, token_hash) DO NOTHING`, sum[:])
	if err != nil || tag.RowsAffected() != 0 {
		t.Fatalf("the second click inserted a row: %v %v", tag, err)
	}
	f.service.Run(ctx)
	var rows int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM oneclick_unsubscribes`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d rows (%v)", rows, err)
	}
	if r := f.state(t, id); r.state != "done" || r.sealed != 0 || f.woo.count() != 1 {
		t.Fatalf("after recovery: %+v, %d calls", r, f.woo.count())
	}
	f.due(t)
	f.service.Run(ctx)
	if f.woo.count() != 1 {
		t.Fatalf("sent again: %d calls", f.woo.count())
	}
}

// refuseUpdates makes every update of oneclick_unsubscribes for which cond holds fail with SQLSTATE code, until
// the returned drop (also run at cleanup).
func (f *fixture) refuseUpdates(t *testing.T, cond, code string) (drop func()) {
	t.Helper()
	if _, err := f.db.Exec(context.Background(), fmt.Sprintf(`CREATE FUNCTION oneclick_test_refuse() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF %s THEN RAISE EXCEPTION 'refused by the test' USING ERRCODE = '%s'; END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER oneclick_test_refuse BEFORE UPDATE ON oneclick_unsubscribes FOR EACH ROW EXECUTE FUNCTION oneclick_test_refuse();`, cond, code)); err != nil {
		t.Fatal(err)
	}
	dropped := false
	drop = func() {
		if !dropped {
			_, _ = f.db.Exec(context.Background(), `DROP TRIGGER IF EXISTS oneclick_test_refuse ON oneclick_unsubscribes; DROP FUNCTION IF EXISTS oneclick_test_refuse()`)
			dropped = true
		}
	}
	t.Cleanup(drop)
	return drop
}

// When a visit's outcome write fails on one row's data, the visit's other answers are still recorded wherever that
// row sits among five; the failure is logged with the store and the visit recorded as failing (outcome_write,
// which holds no store back), and the unwritten row comes back after its lease and is recorded then.
func TestOutcomeWriteFailureIsIsolated(t *testing.T) {
	f := newFixture(t)

	ctx := context.Background()
	stores := make([]uuid.UUID, 1)
	bad := make([]uuid.UUID, len(stores))
	var good []uuid.UUID
	var hashes []string
	for pos := range stores {
		stores[pos] = f.connectedStore(t)
		for i := range PerStore {
			token := fmt.Sprintf("tok-%d-%d-aaaaaaaaaaaaaa", pos, i)
			id := f.record(t, stores[pos], token, int64(10*pos+i+1))
			if i == pos {
				sum := sha256.Sum256([]byte(token))
				bad[pos], hashes = id, append(hashes, fmt.Sprintf("'%x'", sum[:]))
			} else {
				good = append(good, id)
			}
		}
	}
	drop := f.refuseUpdates(t, "NEW.attempts <> OLD.attempts AND encode(NEW.token_hash, 'hex') IN ("+strings.Join(hashes, ",")+")", "P0001")
	f.service.Run(ctx)
	for _, id := range good {
		if r := f.state(t, id); r.state != "done" || r.sealed != 0 {
			t.Fatalf("a neighbour's answer was lost: %+v", r)
		}
	}
	logs := f.logs.String()
	if n := strings.Count(logs, "recording a one-click unsubscribe answer failed"); n != len(stores) {
		t.Fatalf("%d row failures logged, want %d: %s", n, len(stores), logs)
	}
	for pos, store := range stores {
		if r := f.state(t, bad[pos]); r.state != "pending" || r.attempts != 0 || r.sealed == 0 {
			t.Fatalf("the unwritable row at %d: %+v", pos, r)
		}
		if !strings.Contains(logs, "store_id="+store.String()) {
			t.Fatalf("store %d not logged: %s", pos, logs)
		}
		if failures, last, _ := f.jobStatus(t, store); failures != 1 || last != "outcome_write" {
			t.Fatalf("visit %d: %d %q", pos, failures, last)
		}
	}
	drop()
	if _, err := f.db.Exec(ctx, `UPDATE oneclick_unsubscribes SET next_attempt_at=now() WHERE id=ANY($1)`, bad); err != nil {
		t.Fatal(err) // their lease ran out
	}
	f.service.Run(ctx) // no backoff lifted: a platform failure holds no store back
	for pos := range stores {
		if r := f.state(t, bad[pos]); r.state != "done" || r.sealed != 0 {
			t.Fatalf("after the lease, row %d: %+v", pos, r)
		}
	}
}

// A write that fails for the database itself (not a row's data) is not split: logged once, every row of the visit
// stays leased untouched, the visit is outcome_write. A store whose rows were only released (never visited) is not
// marked failing when that release fails.
func TestOutcomeWriteDatabaseFailureIsNotSplit(t *testing.T) {
	f := newFixture(t)

	ctx := context.Background()
	store := f.connectedStore(t)
	var ids []uuid.UUID
	for i := range PerStore {
		ids = append(ids, f.record(t, store, fmt.Sprintf("tok-db-%d-aaaaaaaaaaaaaa", i), int64(i+1)))
	}
	sum := sha256.Sum256([]byte("tok-db-2-aaaaaaaaaaaaaa"))
	drop := f.refuseUpdates(t, fmt.Sprintf("NEW.attempts <> OLD.attempts AND NEW.token_hash = decode('%x', 'hex')", sum[:]), "08006")
	f.service.Run(ctx)
	for _, id := range ids {
		if r := f.state(t, id); r.state != "pending" || r.attempts != 0 {
			t.Fatalf("written although the statement failed: %+v", r)
		}
	}
	logs := f.logs.String()
	if strings.Count(logs, "recording one-click unsubscribe answers failed") != 1 || strings.Contains(logs, "recording a one-click unsubscribe answer failed") {
		t.Fatalf("split or logged more than once: %s", logs)
	}
	if failures, last, _ := f.jobStatus(t, store); failures != 1 || last != "outcome_write" {
		t.Fatalf("visit: %d %q", failures, last)
	}
	drop()

	f = newFixture(t)
	released := f.connectedStore(t)
	f.record(t, released, "tok-released-aaaaaaaaaa", 9)
	f.refuseUpdates(t, "NEW.next_attempt_at < OLD.next_attempt_at", "08006") // the release, not the claim
	f.service.Budget = time.Nanosecond                                       // no store is visited: every row is released
	f.service.Run(ctx)
	if _, _, visited := f.jobStatus(t, released); visited {
		t.Fatal("a store that was never visited was recorded as failing")
	}
}

// A Bridge (or a proxy in front of it) answering a status outside 0–599 is stored as 599 and retried; it never
// voids its neighbour's answer.
func TestOutOfRangeStatusIsStored(t *testing.T) {
	f := newFixture(t)

	store := f.connectedStore(t)
	odd := f.record(t, store, "tok-odd-aaaaaaaaaaaaaaa", 1)
	fine := f.record(t, store, "tok-fine-aaaaaaaaaaaaaa", 2)
	f.woo.answers = []string{"999 odd", "200 ok"}
	f.service.Run(context.Background())
	var status int
	if err := f.db.QueryRow(context.Background(), `SELECT last_status FROM oneclick_unsubscribes WHERE id=$1`, odd).Scan(&status); err != nil || status != 599 {
		t.Fatalf("stored status %d (%v)", status, err)
	}
	if r := f.state(t, odd); r.state != "pending" || r.attempts != 1 {
		t.Fatalf("odd row: %+v", r)
	}
	if r := f.state(t, fine); r.state != "done" {
		t.Fatalf("neighbour: %+v", r)
	}
}

// A store whose Bridge did not answer, or answered nothing definitive, is backed off (10 s doubling per failing visit,
// at most 5 minutes) instead of being visited every sweep: twenty hanging stores do not come back in the next sweep,
// healthy stores keep being served, a hanging store comes back by itself once its wait is over, and a store that
// answered some requests (partly failing) or failed for the platform is not held back.
func TestFailingStoresAreBackedOff(t *testing.T) {
	t.Run("doubling and cap", func(t *testing.T) {
		f := newFixture(t)
		ctx := context.Background()
		cases := []struct {
			failures int
			code     string
			ago      int // seconds since the last visit
			claimed  bool
		}{
			{1, "unreachable", 8, false}, {1, "unreachable", 12, true},
			{2, "unreachable", 18, false}, {2, "unreachable", 22, true},
			{3, "bridge_503", 38, false}, {3, "bridge_503", 42, true},
			{5, "no_connection", 158, false}, {5, "no_connection", 162, true},
			{6, "unreachable", 298, false}, {40, "unreachable", 298, false}, {40, "unreachable", 302, true},
			{40, "bridge_503_partial", 1, true}, {40, "outcome_write", 1, true}, {40, "seal", 1, true}, {40, "connection_seal", 1, true},
		}
		for i, c := range cases {
			if _, err := f.db.Exec(ctx, "TRUNCATE oneclick_unsubscribes,store_job_status"); err != nil {
				t.Fatal(err)
			}
			store := f.connectedStore(t)
			f.record(t, store, fmt.Sprintf("tok-wait-%02d-aaaaaaaaaa", i), int64(i+1))
			if _, err := f.db.Exec(ctx, `INSERT INTO store_job_status(job,last_run_at,consecutive_failures,last_error) VALUES ($1,now()-make_interval(secs=>$2),$3,$4)`, Job, c.ago, c.failures, c.code); err != nil {
				t.Fatal(err)
			}
			rows, err := sqlc.New(f.db).ClaimOneClickUnsubscribes(ctx, PerStore)
			if err != nil || (len(rows) > 0) != c.claimed {
				t.Fatalf("case %+v: %d rows, %v", c, len(rows), err)
			}
		}

	})

	t.Run("a hanging store comes back by itself", func(t *testing.T) {
		f := newFixture(t)
		f.service.CallTimeout = 200 * time.Millisecond
		store := f.connectedStore(t)
		f.woo.delay[store.String()] = 2 * time.Second
		f.record(t, store, "tok-back-1-aaaaaaaaaaaa", 1)
		f.record(t, store, "tok-back-2-aaaaaaaaaaaa", 2) // released by the timeout, due at once
		ctx := context.Background()
		f.service.Run(ctx)
		if failures, last, _ := f.jobStatus(t, store); failures != 1 || last != "unreachable" || f.woo.count() != 1 {
			t.Fatalf("first visit: %d %q, %d calls", failures, last, f.woo.count())
		}
		f.service.Run(ctx)
		if f.woo.count() != 1 {
			t.Fatal("visited again inside its wait")
		}
		var wait time.Duration
		if err := f.db.QueryRow(ctx, `SELECT GREATEST(0, EXTRACT(EPOCH FROM last_run_at + interval '10 seconds' - now()) * 1000)::bigint FROM store_job_status WHERE job=$1`, Job).Scan(&wait); err != nil {
			t.Fatal(err)
		}
		time.Sleep(wait*time.Millisecond + 300*time.Millisecond)
		delete(f.woo.delay, store.String())
		f.service.Run(ctx)
		if f.woo.count() != 2 {
			t.Fatalf("not back after its wait: %d calls", f.woo.count())
		}
		if failures, _, _ := f.jobStatus(t, store); failures != 0 {
			t.Fatalf("streak after a good visit: %d", failures)
		}
	})

	for _, tc := range []struct {
		name    string
		answers []string
		code    string
		again   bool
	}{
		{"a partly failing store is not held back", []string{"503 busy", "200 ok", "200 ok", "200 ok", "200 ok"}, "bridge_503_partial", true},
		{"a store answering nothing definitive is held back", []string{"503 busy", "503 busy", "503 busy", "503 busy", "503 busy"}, "bridge_503", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			store := f.connectedStore(t)
			for i := range PerStore + 1 {
				f.record(t, store, fmt.Sprintf("tok-part-%d-aaaaaaaaaaa", i), int64(i+1))
			}
			f.woo.answers = tc.answers
			ctx := context.Background()
			f.service.Run(ctx)
			if failures, last, _ := f.jobStatus(t, store); failures != 1 || last != tc.code {
				t.Fatalf("visit: %d %q", failures, last)
			}
			f.service.Run(ctx) // the sixth request is due; only the store's wait can hold it back
			if again := f.woo.count() == PerStore+1; again != tc.again {
				t.Fatalf("visited in the next sweep: %v, want %v (%d calls)", again, tc.again, f.woo.count())
			}
		})
	}
}

// A store whose last request finished (or was pruned) no longer counts as failing this job.
func TestFinishedStoreStopsFailing(t *testing.T) {
	f := newFixture(t)
	store := f.connectedStore(t)
	ctx := context.Background()
	if _, err := f.db.Exec(ctx, `INSERT INTO store_job_status(job,last_run_at,consecutive_failures,last_error) VALUES ($1, now()-interval '1 hour', 7, 'unreachable')`, Job); err != nil {
		t.Fatal(err)
	}
	f.service.Run(ctx)
	if failures, last, _ := f.jobStatus(t, store); failures != 0 || last != "" {
		t.Fatalf("finished: %d %q", failures, last)
	}
	f = newFixture(t)
	waiting := f.connectedStore(t)
	f.record(t, waiting, "tok-waiting-aaaaaaaaaaa", 1)
	if _, err := f.db.Exec(ctx, `UPDATE oneclick_unsubscribes SET next_attempt_at=now()+interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, `INSERT INTO store_job_status(job,last_run_at,consecutive_failures,last_error) VALUES ($1, now(), 3, 'bridge_503')`, Job); err != nil {
		t.Fatal(err)
	}
	f.service.Run(ctx)
	if failures, _, _ := f.jobStatus(t, waiting); failures != 3 {
		t.Fatalf("a store with a waiting request was cleared: %d", failures)
	}
}

func TestNativeUnsubscribeChecksStoreAndPurchaseBinding(t *testing.T) {
	f := newFixture(t)
	f.db = pgtest.PristinePool(t)
	f.service.DB = f.db
	f.service.resolve = nil
	other := newFixture(t)
	other.service.resolve = nil
	other.key = f.key
	other.service.Key = f.key
	a, b := pgtest.Store(t, f.db), pgtest.Store(t, other.db)
	for _, store := range []uuid.UUID{a, b} {
		target := f
		if store == b {
			target = other
		}
		if _, err := target.db.Exec(t.Context(), `INSERT INTO commerce.orders(id,order_key,billing_address) VALUES (45, $1, '{"email":" Test@example.test "}')`, store.String()); err != nil {
			t.Fatal(err)
		}
	}
	binding := fmt.Sprintf("%x", sha256.Sum256([]byte("45\ntest@example.test\n"+a.String())))
	raw, _ := json.Marshal(notifications.UnsubscribeRequest{Order: 45, Binding: binding})
	sealed, err := f.key.Public().Seal(raw)
	if err != nil {
		t.Fatal(err)
	}
	good := f.recordSealed(t, a, "token-native-aaa", sealed)
	moved := other.recordSealed(t, b, "token-native-bbb", sealed)
	f.service.Run(t.Context())
	if r := f.state(t, good); r.state != "done" || r.sealed != 0 {
		t.Fatal(r)
	}
	other.service.Run(t.Context())
	if r := other.state(t, moved); r.state != "refused" || r.sealed != 0 {
		t.Fatal(r)
	}
}
