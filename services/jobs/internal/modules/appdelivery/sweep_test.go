package appdelivery

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/modules/eventquarantine"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// fairWorld is a queue of custom applications' deliveries: each application is its own (store,
// application) pair, with its own endpoint behind one recording server.
type fairWorld struct {
	t     *testing.T
	db    *pgxpool.Pool
	key   *sealedbox.PrivateKey
	clock time.Time
	owner uuid.UUID

	mu   sync.Mutex
	hits []fairHit
	// hang makes the pair's endpoint answer only after this long.
	hang    map[uuid.UUID]time.Duration
	handler http.Handler
	srv     *httptest.Server
}

type fairHit struct {
	pair     uuid.UUID
	delivery string
	at       time.Time
}

func newFairWorld(t *testing.T) *fairWorld {
	t.Helper()
	w := &fairWorld{t: t, db: pgtest.IsolatedPool(t), clock: time.Now().UTC().Truncate(time.Microsecond), owner: uuid.New(), hang: map[uuid.UUID]time.Duration{}}
	w.key, _ = sealedbox.GenerateKey()
	if _, err := w.db.Exec(context.Background(), `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Owner','x')`, w.owner, w.owner.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	w.handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// Read to the end, so the server notices when the client gives up (the request's context ends).
		_, _ = io.Copy(io.Discard, r.Body)
		pair, _ := uuid.Parse(r.URL.Query().Get("pair"))
		w.mu.Lock()
		w.hits = append(w.hits, fairHit{pair: pair, delivery: r.Header.Get(HeaderDelivery), at: time.Now()})
		hang := w.hang[pair]
		w.mu.Unlock()
		if hang > 0 {
			select {
			case <-time.After(hang):
			case <-r.Context().Done():
			}
		}
		rw.WriteHeader(http.StatusNoContent)
	})
	w.srv = w.host()
	return w
}

// host is another endpoint host (its own port) behind the same recording handler.
func (w *fairWorld) host() *httptest.Server {
	srv := httptest.NewServer(w.handler)
	w.t.Cleanup(srv.Close)
	return srv
}

// application is a new store with an active custom application subscribed to product.changed, on the
// world's first host.
func (w *fairWorld) application() uuid.UUID { return w.applicationOn(w.srv) }

// applicationOn is a new store's custom application whose endpoint is on srv.
func (w *fairWorld) applicationOn(srv *httptest.Server) uuid.UUID {
	w.t.Helper()
	pgtest.Store(w.t, w.db)
	app := uuid.New()
	sealed := sealedDestination(w.t, w.key, app, srv.URL+"/hooks?pair="+app.String(), "erp_signing_secret_0123456789abcdef")
	if _, err := w.db.Exec(context.Background(), `INSERT INTO application_installations(id,creator_id,name,topics,desired_state,revision,config,created_at,updated_at) VALUES ($1, $2, 'ERP', '{product.changed}', 'active', 1, $3, now(), now())`, app, w.owner, sealed); err != nil {
		w.t.Fatal(err)
	}
	return app
}

// queue adds n due deliveries for the application, due from `age` ago (older first).
func (w *fairWorld) queue(app uuid.UUID, n int, age time.Duration) []uuid.UUID {
	w.t.Helper()
	ids := make([]uuid.UUID, 0, n)
	for i := range n {
		id := uuid.New()
		due := w.clock.Add(-age + time.Duration(i)*time.Millisecond)
		if _, err := w.db.Exec(context.Background(), `INSERT INTO app_event_deliveries(id,event_id,application_id,revision,topic,body,state,next_attempt_at,deadline_at,created_at) SELECT $1, $2, id, 1, 'product.changed', '{"id":"x"}', 'pending', $3, $4, $3 FROM application_installations WHERE id=$5`, id, uuid.New(), due, w.clock.Add(Window), app); err != nil {
			w.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func (w *fairWorld) service(concurrency int, client *http.Client) *Service {
	if client == nil {
		client = w.srv.Client()
	}
	return &Service{DB: w.db, Sealing: w.key, HTTP: client, AllowLoopback: true, Now: func() time.Time { return w.clock }, Concurrency: concurrency}
}

func (w *fairWorld) recorded() []fairHit {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]fairHit(nil), w.hits...)
}

func (w *fairWorld) states(ids []uuid.UUID) map[string]int {
	w.t.Helper()
	out := map[string]int{}
	for _, id := range ids {
		var state string
		var attempts int
		if err := w.db.QueryRow(context.Background(), `SELECT state,attempts FROM app_event_deliveries WHERE id=$1`, id).Scan(&state, &attempts); err != nil {
			w.t.Fatal(err)
		}
		out[state]++
		if state == "pending" && attempts != 0 {
			w.t.Fatalf("a pending delivery has %d attempts counted", attempts)
		}
	}
	return out
}

// sentTo is how many requests the pair's endpoint received.
func (w *fairWorld) sentTo(pair uuid.UUID) int {
	n := 0
	for _, h := range w.recorded() {
		if h.pair == pair {
			n++
		}
	}
	return n
}

// row is a delivery's bookkeeping.
type row struct {
	state                   string
	attempts, totalAttempts int
	lease                   string
}

func (w *fairWorld) row(id uuid.UUID) row {
	w.t.Helper()
	var r row
	if err := w.db.QueryRow(context.Background(), `SELECT state,attempts,total_attempts,COALESCE(lease_until::text,'') FROM app_event_deliveries WHERE id=$1`, id).Scan(&r.state, &r.attempts, &r.totalAttempts, &r.lease); err != nil {
		w.t.Fatal(err)
	}
	return r
}

func once(t *testing.T, hits []fairHit) {
	t.Helper()
	seen := map[string]bool{}
	for _, h := range hits {
		if seen[h.delivery] {
			t.Fatalf("delivery %s was sent twice", h.delivery)
		}
		seen[h.delivery] = true
	}
}

// CASE-FAIR-CUSTOM: a pair with a large, older backlog takes at most PerPair places in a turn; every
// other pair's delivery goes out in the first turn, and the sweep goes on until nothing is due.
func TestSweepServesEveryPairBeforeABacklog(t *testing.T) {
	w := newFairWorld(t)
	big := w.application()
	backlog := w.queue(big, 30, time.Hour)
	var small []uuid.UUID
	all := append([]uuid.UUID(nil), backlog...)
	for range 5 {
		app := w.application()
		small = append(small, app)
		all = append(all, w.queue(app, 1, time.Minute)...)
	}
	if err := w.service(1, nil).Deliver(context.Background()); err != nil {
		t.Fatal(err)
	}
	hits := w.recorded()
	once(t, hits)
	if len(hits) != 35 {
		t.Fatalf("one sweep sent %d of 35 due deliveries", len(hits))
	}
	if got := w.states(all); got["accepted"] != 35 {
		t.Fatalf("states after the sweep: %v", got)
	}
	last := -1
	for i, h := range hits {
		for _, app := range small {
			if h.pair == app {
				last = i
			}
		}
	}
	before := 0
	for _, h := range hits[:last] {
		if h.pair == big {
			before++
		}
	}
	if before > PerPair {
		t.Fatalf("%d of the backlog went before the last small pair's delivery (at most %d)", before, PerPair)
	}
}

// CASE-HANGING-PAIR: a pair whose endpoint does not answer holds the others back by one send
// sub-timeout at most, and its attempts are recorded as retries.
func TestSweepHangingEndpointDelaysOthersOnce(t *testing.T) {
	w := newFairWorld(t)
	dead := w.applicationOn(w.host())
	w.hang[dead] = 5 * time.Second
	stuck := w.queue(dead, 10, time.Hour)
	var others []uuid.UUID
	for range 4 {
		others = append(others, w.queue(w.application(), 1, time.Minute)...)
	}
	// The client's timeout stands in for SendTimeout (15 s) to keep the test short.
	const sub = 500 * time.Millisecond
	s := w.service(2, &http.Client{Timeout: sub})
	start := time.Now()
	if err := s.Deliver(context.Background()); err != nil {
		t.Fatal(err)
	}
	hits := w.recorded()
	once(t, hits)
	var lastOther time.Time
	for _, h := range hits {
		if h.pair != dead && h.at.After(lastOther) {
			lastOther = h.at
		}
	}
	if got := w.states(others); got["accepted"] != 4 {
		t.Fatalf("other pairs: %v", got)
	}
	// One sub-timeout plus scheduling; two would be 2 × sub.
	if delay := lastOther.Sub(start); delay > sub+sub/2 {
		t.Fatalf("the other pairs waited %s behind a hanging endpoint (sub-timeout %s)", delay, sub)
	}
	// What was sent timed out and waits for its retry; the rest of the pair was given back untouched
	// once its host stopped answering (states fails on a pending row with an attempt counted).
	if got := w.states(stuck); got["retry"] == 0 || got["retry"] != w.sentTo(dead) || got["retry"]+got["pending"] != 10 {
		t.Fatalf("the hanging pair's deliveries: %v, %d sent", got, w.sentTo(dead))
	}
}

// hangingHost is one app installed in many stores whose endpoint host stops answering: pairs (one
// store's application each) with two due deliveries, the older one a retry with an attempt already
// counted (or a send whose worker died, its lease ended); and a healthy app in other stores on another host, whose deliveries are newer.
type hangingHost struct {
	dead    []uuid.UUID                // the hanging host's pairs
	rows    map[uuid.UUID][2]uuid.UUID // each dead pair's deliveries, oldest first
	before  map[uuid.UUID]row
	healthy []uuid.UUID // the healthy app's deliveries
}

func newHangingHost(w *fairWorld, pairs, healthy int) hangingHost {
	w.t.Helper()
	h := hangingHost{rows: map[uuid.UUID][2]uuid.UUID{}, before: map[uuid.UUID]row{}}
	dead := w.host()
	for i := range pairs {
		app := w.applicationOn(dead)
		w.hang[app] = 10 * time.Second
		ids := w.queue(app, 2, time.Hour)
		// Every third pair's older delivery was being sent by a worker that died: its lease has ended.
		older := `UPDATE app_event_deliveries SET state='retry',attempts=1,total_attempts=1 WHERE id=$1`
		if i%3 == 0 {
			older = `UPDATE app_event_deliveries SET state='sending',attempts=1,total_attempts=1,lease_until=next_attempt_at WHERE id=$1`
		}
		if _, err := w.db.Exec(context.Background(), older, ids[0]); err != nil {
			w.t.Fatal(err)
		}
		h.dead = append(h.dead, app)
		h.rows[app] = [2]uuid.UUID{ids[0], ids[1]}
		for _, id := range ids {
			h.before[id] = w.row(id)
		}
	}
	for range healthy {
		h.healthy = append(h.healthy, w.queue(w.applicationOn(w.srv), 1, time.Minute)...)
	}
	return h
}

// check: the healthy app's deliveries were each accepted once; of the hanging host's deliveries, those
// sent count one attempt and wait for their retry, every other one is exactly as it was (state and
// attempts), and within a pair a newer delivery was never sent while an older one was held back.
func (h hangingHost) check(t *testing.T, w *fairWorld) (sent int) {
	t.Helper()
	once(t, w.recorded())
	if got := w.states(h.healthy); got["accepted"] != len(h.healthy) {
		t.Fatalf("the healthy app's deliveries: %v", got)
	}
	for _, app := range h.dead {
		n := w.sentTo(app)
		sent += n
		ids := h.rows[app]
		for i, id := range ids {
			got, was := w.row(id), h.before[id]
			attempted := got.attempts == was.attempts+1
			switch {
			case got.state == "sending" && got != was:
				t.Fatalf("delivery %d of a hanging pair is left sending: %+v", i, got)
			case attempted && (got.state != "retry" || got.totalAttempts != was.totalAttempts+1):
				t.Fatalf("delivery %d of a hanging pair was sent but recorded as %+v (before %+v)", i, got, was)
			case !attempted && got != was:
				t.Fatalf("delivery %d of a hanging pair was held back but changed: %+v, before %+v", i, got, was)
			}
		}
		older, newer := w.row(ids[0]).attempts > h.before[ids[0]].attempts, w.row(ids[1]).attempts > h.before[ids[1]].attempts
		if newer && !older {
			t.Fatal("a pair's newer delivery was sent while its older one was held back")
		}
		if want := btoi(older) + btoi(newer); n != want {
			t.Fatalf("a hanging pair got %d requests for %d recorded attempts", n, want)
		}
	}
	return sent
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// CASE-HOST-BOUND: an app whose endpoint host hangs is installed in many stores (a pair each); a
// healthy app's deliveries are not held behind those pairs. The host costs the sweep one send
// sub-timeout: once a send to it ends without an answer, the rest of its pairs are left for the next
// sweep, untouched, so neither the dead app nor anybody else loses an attempt to the skip.
func TestSweepSkipsAHangingHostForTheRestOfTheSweep(t *testing.T) {
	w := newFairWorld(t)
	h := newHangingHost(w, 40, 6)
	// Long enough that a loaded test database's claims and saves stay well inside half of it.
	const sub = time.Second
	s := w.service(2, &http.Client{Timeout: sub})
	start := time.Now()
	if err := s.Deliver(context.Background()); err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	sent := h.check(t, w)
	// The first batch's sends to the hanging host (one wave of the two workers) are all it gets.
	if sent == 0 || sent > 2 {
		t.Fatalf("%d sends went to the hanging host, want one wave (1-2)", sent)
	}
	var last time.Time
	for _, hit := range w.recorded() {
		if w.hang[hit.pair] == 0 && hit.at.After(last) {
			last = hit.at
		}
	}
	// Without the skip the 40 pairs take 40 waves of the sub-timeout before the last healthy delivery;
	// one wave is proven by the count above, so the time only has to rule out a second (loaded test
	// databases add a few hundred milliseconds of claims and saves).
	if delay := last.Sub(start); delay >= 2*sub {
		t.Fatalf("the healthy app waited %s behind the hanging host (sub-timeout %s)", delay, sub)
	}
	if took > sub+2*time.Second {
		t.Fatalf("the sweep took %s", took)
	}
	// The next sweep tries the host again: the skip lasts one sweep.
	if err := s.Deliver(context.Background()); err != nil {
		t.Fatal(err)
	}
	if again := h.check(t, w); again <= sent {
		t.Fatalf("the next sweep sent nothing more to the hanging host (%d, then %d)", sent, again)
	}
}

// CASE-HOST-BOUND-REPLICAS: two replicas sweep the same queue at once, each with its own view of the
// hanging host: every healthy delivery is sent once and on time, each replica spends at most one wave
// on the host, and the skipped deliveries keep their bookkeeping.
func TestConcurrentSweepsSkipAHangingHost(t *testing.T) {
	w := newFairWorld(t)
	h := newHangingHost(w, 40, 6)
	// Long enough that a loaded test database's claims and saves stay well inside half of it.
	const sub = time.Second
	start := time.Now()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		s := w.service(2, &http.Client{Timeout: sub})
		wg.Go(func() { errs <- s.Deliver(context.Background()) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took > sub+2*time.Second {
		t.Fatalf("the sweeps took %s", took)
	}
	if sent := h.check(t, w); sent == 0 || sent > 4 {
		t.Fatalf("%d sends went to the hanging host, want at most one wave per replica (4)", sent)
	}
}

// CASE-BUDGET-BOOKKEEPING: the budget ends a sweep whose backlog never drains; what was attempted is
// recorded, what was not is untouched, nothing is left leased.
func TestSweepBudgetEndsWithBookkeeping(t *testing.T) {
	w := newFairWorld(t)
	var ids []uuid.UUID
	for range 3 {
		app := w.application()
		w.hang[app] = 5 * time.Second
		ids = append(ids, w.queue(app, 40, time.Hour)...)
	}
	const sub = 200 * time.Millisecond
	s := w.service(2, &http.Client{Timeout: sub})
	s.Budget = 500 * time.Millisecond
	start := time.Now()
	if err := s.Deliver(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The last batch starts before the budget ends: two sends per worker, then the saves.
	if took := time.Since(start); took > s.Budget+2*sub+time.Second {
		t.Fatalf("the sweep took %s with a %s budget", took, s.Budget)
	}
	got := w.states(ids)
	if got["sending"] != 0 || got["retry"] == 0 || got["pending"] == 0 || got["retry"]+got["pending"] != len(ids) {
		t.Fatalf("after the budget: %v", got)
	}
	if hits := w.recorded(); len(hits) != got["retry"] {
		t.Fatalf("%d requests for %d recorded attempts", len(hits), got["retry"])
	}
	once(t, w.recorded())
}

// CASE-DEADLINE-BOOKKEEPING: the task's context ends while sends hang; they are cut and their
// outcomes are still written.
func TestSweepDeadlineKeepsFinishedBookkeeping(t *testing.T) {
	w := newFairWorld(t)
	var ids []uuid.UUID
	for range 2 {
		app := w.application()
		w.hang[app] = 5 * time.Second
		ids = append(ids, w.queue(app, 1, time.Hour)...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := w.service(2, nil).Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	if got := w.states(ids); got["retry"] != 2 {
		t.Fatalf("after the deadline: %v", got)
	}
}

// CASE-TWO-REPLICAS: two processes, each with its own cursor, sweep the same queue at once; SKIP
// LOCKED and the due test at the lock keep every delivery to one send.
func TestConcurrentSweepsDeliverOnce(t *testing.T) {
	w := newFairWorld(t)
	var ids []uuid.UUID
	for i := range 8 {
		app := w.application()
		w.hang[app] = 20 * time.Millisecond
		ids = append(ids, w.queue(app, 1+i%3*4, time.Hour)...)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		s := w.service(2, nil)
		wg.Go(func() { errs <- s.Deliver(context.Background()) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	hits := w.recorded()
	once(t, hits)
	if got := w.states(ids); len(hits) != len(ids) || got["accepted"] != len(ids) {
		t.Fatalf("%d requests for %d deliveries: %v", len(hits), len(ids), got)
	}
}

// CASE-BOUNDS: nothing a sweep claimed can come due again within it (the first retry and the lease are
// both beyond the budget), and a full batch whose every endpoint hangs ends inside its lease.
func TestSweepBoundsFitLeaseAndRetry(t *testing.T) {
	if Budget >= RetryAfter[0] || Budget >= Lease {
		t.Fatalf("budget %s must stay below the first retry %s and the lease %s", Budget, RetryAfter[0], Lease)
	}
	for _, concurrency := range []int{1, 4, 32} {
		waves := (Batch(concurrency) + concurrency - 1) / concurrency
		if worst := time.Duration(waves)*(SendTimeout+5*time.Second) + 5*time.Second; worst >= Lease {
			t.Fatalf("concurrency %d: a batch may take %s, beyond the lease %s", concurrency, worst, Lease)
		}
	}
	if PerPair < 1 {
		t.Fatal("a pair must get a place in every turn")
	}
}

// CASE-CONSUMERS-MARK-MALFORMED: an event the apps consumer cannot decode is the event's fault.
func TestAppsConsumerMarksMalformedEvents(t *testing.T) {
	s := &Service{DB: pgtest.Pool(t), Now: time.Now}
	for _, raw := range []string{`not json`, `{"id":"not-a-uuid","store_id":"` + uuid.NewString() + `","type":"product.changed"}`, `{"time":"yesterday"}`} {
		if class := eventquarantine.Class(s.Consume(context.Background(), []byte(raw))); class != eventquarantine.ClassMalformed {
			t.Fatalf("%s: class %q", raw, class)
		}
	}
}

// CASE-SILENT-NOT-REFUSED: only a host that does not answer in time is skipped for the sweep: the
// production client's header timeout and the overall timeout count as silence; a refused connection
// or an error answer is quick and does not.
func TestSendTellsSilenceFromRefusal(t *testing.T) {
	hang := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-time.After(5 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer hang.Close()
	failing := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(http.StatusServiceUnavailable) }))
	defer failing.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	headers := &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 100 * time.Millisecond}}
	overall := &http.Client{Timeout: 100 * time.Millisecond}
	req := func(url string) Request {
		return Request{URL: url + "/hooks", Secret: "s", Topic: "product.changed", Event: uuid.New(), Delivery: uuid.New(), Body: []byte(`{}`)}
	}
	for name, c := range map[string]struct {
		client *http.Client
		url    string
		silent bool
	}{
		"header timeout":  {headers, hang.URL, true},
		"overall timeout": {overall, hang.URL, true},
		"refused":         {overall, closed.URL, false},
		"error answer":    {overall, failing.URL, false},
	} {
		if o := Send(context.Background(), c.client, true, time.Now(), req(c.url)); o.TimedOut != c.silent {
			t.Errorf("%s: %+v", name, o)
		}
	}
	if HostOf("https://Hooks.Example.com/a?b=c") != "hooks.example.com" || HostOf("http://127.0.0.1:8080/x") != "127.0.0.1:8080" {
		t.Fatal("HostOf")
	}
}

// CASE-DEADLINE-RELEASE: the task's context ends while a send hangs and another claimed delivery waits
// for a worker: the hanging one is recorded as a retry, the waiting one is given back untouched instead
// of being left sending (which would have counted an attempt that never happened).
func TestSweepDeadlineGivesBackUnsentClaims(t *testing.T) {
	w := newFairWorld(t)
	var ids []uuid.UUID
	for range 2 {
		app := w.applicationOn(w.host())
		w.hang[app] = 5 * time.Second
		ids = append(ids, w.queue(app, 1, time.Hour)...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := w.service(1, nil).Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	if got := w.states(ids); got["retry"] != 1 || got["pending"] != 1 || len(w.recorded()) != 1 {
		t.Fatalf("after the deadline: %v, %d sent", got, len(w.recorded()))
	}
}

// CASE-CLAIMS-TAKE-TURNS: one replica's claim is under way (it has taken a pair's older delivery and
// not committed) when another replica sweeps. The second claim waits for the first, sees the older
// delivery in flight and leaves the pair alone; without the wait both claims read the same snapshot,
// SKIP LOCKED passes over the older delivery and the second replica sends the newer one, which breaks
// the pair's order if the first replica then holds the older one back (CASE-HOST-BOUND-REPLICAS).
func TestClaimWaitsForAnotherReplicasClaim(t *testing.T) {
	w := newFairWorld(t)
	ctx := context.Background()
	app := w.application()
	ids := w.queue(app, 2, time.Hour)
	newer := w.row(ids[1])

	tx, err := w.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	first, err := claimApplicationDeliveries(ctx, sqlc.New(tx), sqlc.ClaimApplicationDeliveriesParams{Now: w.clock, PerPair: PerPair, Batch: 1, LeaseUntil: stamp(w.clock.Add(Lease))})
	if err != nil || len(first) != 1 || first[0].ID != ids[0] {
		t.Fatalf("the first replica's claim: %v, %v", first, err)
	}

	done := make(chan error, 1)
	go func() { done <- w.service(2, nil).Deliver(ctx) }()
	// The second replica either waits for a lock (the first claim's) or, without the wait, finishes.
	finished, deadline := false, time.Now().Add(10*time.Second)
	for !finished {
		var waiting int
		if err := w.db.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND pid<>pg_backend_pid()`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		select {
		case err := <-done:
			finished = true
			done <- err
		case <-time.After(5 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("the second replica neither waited nor finished")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := w.sentTo(app); n != 0 {
		t.Fatalf("the second replica sent %d of the pair's deliveries while the first had its older one", n)
	}
	if got := w.row(ids[1]); got != newer {
		t.Fatalf("the pair's newer delivery was claimed by the second replica: %+v, before %+v", got, newer)
	}

	// The first replica holds its delivery back (its host went silent): the next sweep sends both.
	if err := Release(ctx, w.db, w.clock, []Claim{{ID: first[0].ID, Attempts: first[0].Attempts, Round: first[0].Round, PriorState: first[0].PriorState, PriorLease: first[0].PriorLease}}); err != nil {
		t.Fatal(err)
	}
	if err := w.service(2, nil).Deliver(ctx); err != nil {
		t.Fatal(err)
	}
	once(t, w.recorded())
	if got := w.states(ids); got["accepted"] != 2 {
		t.Fatalf("after the first replica gave its delivery back: %v", got)
	}
}
