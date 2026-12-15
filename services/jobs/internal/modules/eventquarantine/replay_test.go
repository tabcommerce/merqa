package eventquarantine

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

// replayWorld is a real event log topic, one consumer group whose handler the test sets, and the
// replay worker for it.
type replayWorld struct {
	t        *testing.T
	db       *pgxpool.Pool
	topic    string
	store    uuid.UUID
	consumer *Consumer
	replayer *Replayer
	// consume is the group's handler; calls counts its runs.
	consume func(context.Context, []byte) error
	calls   atomic.Int32
}

func newReplayWorld(t *testing.T) *replayWorld {
	t.Helper()
	db := roletest.SchemaOnly(t, pgtest.IsolatedPool(t))
	w := &replayWorld{t: t, db: db, topic: "test_" + strings.ReplaceAll(uuid.NewString(), "-", ""), store: pgtest.Store(t, db)}
	if err := eventbus.Initialize(context.Background(), db, w.topic); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), "DROP TABLE "+pgx.Identifier{"watermill_" + w.topic}.Sanitize()+", "+pgx.Identifier{"watermill_offsets_" + w.topic}.Sanitize())
	})
	w.consumer = &Consumer{DB: db, Topic: w.topic, Group: group(), Logger: discard(), Now: time.Now, Consume: func(ctx context.Context, raw []byte) error {
		w.calls.Add(1)
		return w.consume(ctx, raw)
	}}
	w.replayer = &Replayer{DB: db, Topic: w.topic, Consumers: []*Consumer{w.consumer}, Logger: discard(), Now: time.Now}
	return w
}

// quarantined publishes an event and has the group quarantine it with err, as the live consumer does.
func (w *replayWorld) quarantined(err error) (string, []byte) {
	w.t.Helper()
	id := uuid.NewString()
	payload := []byte(`{"id":"` + id + `","store_id":"` + w.store.String() + `","type":"order.created"}`)
	tx, txErr := w.db.Begin(context.Background())
	if txErr != nil {
		w.t.Fatal(txErr)
	}
	if e := eventbus.PublishTx(context.Background(), tx, w.topic, id, payload, discard()); e != nil {
		w.t.Fatal(e)
	}
	if e := tx.Commit(context.Background()); e != nil {
		w.t.Fatal(e)
	}
	w.consume = func(context.Context, []byte) error { return err }
	if !w.consumer.handle(context.Background(), id, payload) {
		w.t.Fatal("not quarantined")
	}
	w.calls.Store(0)
	w.queued(id)
	return id, payload
}

// queued marks the row as the Ops API does when it queues the replay.
func (w *replayWorld) queued(id string) {
	w.t.Helper()
	if _, err := w.db.Exec(context.Background(), `UPDATE event_quarantine SET replay_queued_at=now() WHERE consumer=$1 AND event_id=$2`, w.consumer.Group, id); err != nil {
		w.t.Fatal(err)
	}
}

func (w *replayWorld) replay(id string) error {
	return w.replayer.Work(context.Background(), &river.Job[platformevents.ReplayArgs]{JobRow: &rivertype.JobRow{}, Args: platformevents.ReplayArgs{Consumer: w.consumer.Group, EventID: id, StaffID: uuid.New()}})
}

type replayRow struct {
	class, error, outcome string
	queued, replayed      bool
}

// row is the quarantine row, or false when it is gone.
func (w *replayWorld) row(id string) (replayRow, bool) {
	w.t.Helper()
	var r replayRow
	var outcome *string
	err := w.db.QueryRow(context.Background(), `SELECT class,error,replay_outcome,replay_queued_at IS NOT NULL,replayed_at IS NOT NULL FROM event_quarantine WHERE consumer=$1 AND event_id=$2`, w.consumer.Group, id).
		Scan(&r.class, &r.error, &outcome, &r.queued, &r.replayed)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false
	}
	if err != nil {
		w.t.Fatal(err)
	}
	if outcome != nil {
		r.outcome = *outcome
	}
	return r, true
}

// CASE-REPLAY-SUCCESS: once the cause is fixed, a replay runs the group's handler on the original
// message, byte for byte, and the row leaves the quarantine; a second replay finds nothing to do and
// does not run the handler again.
func TestReplayRunsTheHandlerOnceAndForgetsTheRow(t *testing.T) {
	w := newReplayWorld(t)
	id, payload := w.quarantined(pgErr("23514"))
	var got []byte
	w.consume = func(_ context.Context, raw []byte) error { got = raw; return nil }
	if err := w.replay(id); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.row(id); ok || w.calls.Load() != 1 || string(got) != string(payload) {
		t.Fatalf("after the replay: row kept %v, %d runs, payload %q", ok, w.calls.Load(), got)
	}
	if err := w.replay(id); err != nil || w.calls.Load() != 1 {
		t.Fatalf("a second replay: %v, %d runs", err, w.calls.Load())
	}
}

// CASE-REPLAY-REFUSED: a message that has left the log, or whose payload no longer has the digest the
// quarantine recorded, is not replayed: the handler does not run and the row says why.
func TestReplayRefusesAMessageGoneOrChanged(t *testing.T) {
	w := newReplayWorld(t)
	gone, _ := w.quarantined(pgErr("22P02"))
	if _, err := w.db.Exec(context.Background(), `DELETE FROM `+pgx.Identifier{"watermill_" + w.topic}.Sanitize()+` WHERE uuid=$1`, gone); err != nil {
		t.Fatal(err)
	}
	changed, _ := w.quarantined(pgErr("22P02"))
	if _, err := w.db.Exec(context.Background(), `UPDATE event_quarantine SET payload_sha256=sha256('other') WHERE event_id=$1`, changed); err != nil {
		t.Fatal(err)
	}
	w.consume = func(context.Context, []byte) error { return nil }
	for id, want := range map[string]string{gone: OutcomeNotInLog, changed: OutcomeDigestMismatch} {
		if err := w.replay(id); err != nil {
			t.Fatal(err)
		}
		if r, ok := w.row(id); !ok || r.outcome != want || r.class != ClassInvalidData || r.queued || !r.replayed {
			t.Fatalf("%s: %+v (kept %v)", want, r, ok)
		}
	}
	if w.calls.Load() != 0 {
		t.Fatalf("the handler ran %d times", w.calls.Load())
	}
}

// CASE-REPLAY-REFAILS: a deterministic failure keeps the row with the new class, error and time; a
// transient one keeps its class and error and says to try later.
func TestReplayFailureKeepsTheRow(t *testing.T) {
	w := newReplayWorld(t)
	id, _ := w.quarantined(Malformed(errors.New("cannot read")))
	w.consume = func(context.Context, []byte) error { return pgErr("23505") }
	if err := w.replay(id); err != nil {
		t.Fatal(err)
	}
	if r, ok := w.row(id); !ok || r.class != ClassConstraint || !strings.Contains(r.error, "23505") || r.outcome != OutcomeFailed || r.queued || !r.replayed {
		t.Fatalf("after a deterministic failure: %+v (kept %v)", r, ok)
	}
	w.queued(id)
	w.consume = func(context.Context, []byte) error { return pgErr("40001") }
	if err := w.replay(id); err != nil {
		t.Fatal(err)
	}
	if r, ok := w.row(id); !ok || r.class != ClassConstraint || !strings.Contains(r.error, "23505") || r.outcome != OutcomeRetryLater || r.queued {
		t.Fatalf("after a transient failure: %+v (kept %v)", r, ok)
	}
}

// CASE-REPLAY-ORDER: a consumer whose events must not be applied out of order says when a later event
// about the same subject was processed; the replay is then refused and the handler does not run.
func TestReplayRefusesASupersededEvent(t *testing.T) {
	w := newReplayWorld(t)
	id, _ := w.quarantined(pgErr("23514"))
	var asked string
	w.consumer.Superseded = func(_ context.Context, event string) (bool, error) { asked = event; return true, nil }
	w.consume = func(context.Context, []byte) error { return nil }
	if err := w.replay(id); err != nil {
		t.Fatal(err)
	}
	if r, ok := w.row(id); !ok || r.outcome != OutcomeSuperseded || asked != id || w.calls.Load() != 0 {
		t.Fatalf("%+v (kept %v), asked %q, %d runs", r, ok, asked, w.calls.Load())
	}
}

// CASE-REPLAY-CONCURRENT: two replays of the same row at once (two operators, two Jobs replicas) run the
// handler once: the second finds the row held and leaves it to the first.
func TestConcurrentReplaysRunTheHandlerOnce(t *testing.T) {
	w := newReplayWorld(t)
	id, _ := w.quarantined(pgErr("23514"))
	started, release := make(chan struct{}), make(chan struct{})
	w.consume = func(context.Context, []byte) error {
		close(started)
		<-release
		return nil
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Go(func() { errs <- w.replay(id) })
	<-started
	wg.Go(func() { errs <- w.replay(id) })
	// The second replay returns while the first still holds the row.
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := w.row(id); ok || w.calls.Load() != 1 {
		t.Fatalf("row kept %v, %d runs", ok, w.calls.Load())
	}
}

func TestReplayCallbacksShareDeadline(t *testing.T) {
	w := newReplayWorld(t)
	id, _ := w.quarantined(pgErr("23514"))
	var guard time.Time
	w.consumer.Superseded = func(ctx context.Context, _ string) (bool, error) {
		guard, _ = ctx.Deadline()
		if guard.IsZero() || time.Until(guard) > replayTimeout {
			t.Errorf("guard deadline %v", guard)
		}
		return false, nil
	}
	w.consume = func(ctx context.Context, _ []byte) error {
		d, _ := ctx.Deadline()
		if !guard.Equal(d) {
			t.Errorf("handler deadline %v, guard %v", d, guard)
		}
		return nil
	}
	if err := w.replay(id); err != nil {
		t.Fatal(err)
	}
}
