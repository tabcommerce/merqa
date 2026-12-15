package eventquarantine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

func pgErr(code string) error {
	return fmt.Errorf("query: %w", &pgconn.PgError{Code: code, Message: "fixture " + code})
}

// CASE-CLASSIFY: only an undecodable payload, a data exception (22) and an integrity violation (23)
// can never succeed; everything else is retried.
func TestClassify(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{Malformed(errors.New("invalid character 'x'")), ClassMalformed},
		{fmt.Errorf("consume: %w", Malformed(&json.SyntaxError{})), ClassMalformed},
		{pgErr("22001"), ClassInvalidData},
		{pgErr("22P02"), ClassInvalidData},
		{pgErr("22021"), ClassInvalidData},
		{pgErr("23514"), ClassConstraint},
		{pgErr("23503"), ClassConstraint},
		{errors.Join(pgErr("23505"), nil), ClassConstraint},
		// Transient: retried, never recorded.
		{nil, ""},
		{context.Canceled, ""},
		{context.DeadlineExceeded, ""},
		{errors.Join(pgErr("22001"), context.Canceled), ""},
		{errors.Join(Malformed(errors.New("x")), context.DeadlineExceeded), ""},
		{pgErr("08006"), ""},
		{pgErr("08001"), ""},
		{pgErr("40001"), ""},
		{pgErr("40P01"), ""},
		{pgErr("53300"), ""},
		{pgErr("57014"), ""},
		{pgErr("55P03"), ""},
		{pgErr("25P03"), ""},
		{pgErr("57P01"), ""},
		{pgErr("42P01"), ""},
		{pgErr("XX000"), ""},
		{errors.New("connection reset by peer"), ""},
		{&json.SyntaxError{}, ""}, // unmarked: the consumer did not say the payload is at fault
	}
	for _, c := range cases {
		if got := Class(c.err); got != c.want {
			t.Errorf("Class(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

type recorder struct {
	mu   sync.Mutex
	seen []string
}

func (r *recorder) add(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, id)
}

func (r *recorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.seen...)
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type quarantined struct {
	Store  *uuid.UUID
	Class  string
	Error  string
	Digest []byte
}

func rows(t *testing.T, db *pgxpool.Pool, consumer, event string) []quarantined {
	t.Helper()
	r, err := db.Query(context.Background(), `SELECT CASE WHEN scope='store' THEN (SELECT store_id FROM store_identity) END,class,error,payload_sha256 FROM event_quarantine WHERE consumer=$1 AND event_id=$2`, consumer, event)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(r, func(row pgx.CollectableRow) (quarantined, error) {
		var q quarantined
		return q, row.Scan(&q.Store, &q.Class, &q.Error, &q.Digest)
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func group() string { return "test_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "") }

// CASE-QUARANTINE-ONCE: each deterministic class is written once, with what an operator needs to find
// the event, and the event is acknowledged; the same event handled again adds nothing.
func TestQuarantineRecordsOnceAndAcknowledges(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := context.Background()
	store := pgtest.Store(t, db)
	for _, c := range []struct {
		err   error
		class string
	}{
		{Malformed(errors.New("json: cannot unmarshal number into Go struct field .id of type string")), ClassMalformed},
		{pgErr("22021"), ClassInvalidData},
		{pgErr("23514"), ClassConstraint},
	} {
		consumer := &Consumer{DB: db, Group: group(), Logger: discard(), Now: time.Now, Consume: func(context.Context, []byte) error { return c.err }}
		event := uuid.NewString()
		payload := []byte(`{"id":"` + event + `","store_id":"` + store.String() + `","bad":"\u0000` + strings.Repeat("x", 500) + `"}`)
		for range 2 {
			if !consumer.handle(ctx, event, payload) {
				t.Fatalf("%s: not acknowledged", c.class)
			}
		}
		got := rows(t, db, consumer.Group, event)
		digest := sha256.Sum256(payload)
		if len(got) != 1 || got[0].Class != c.class || got[0].Store == nil || *got[0].Store != store || !bytes.Equal(got[0].Digest, digest[:]) ||
			got[0].Error == "" || len([]rune(got[0].Error)) > 300 || strings.ContainsRune(got[0].Error, 0) {
			t.Fatalf("%s: %+v", c.class, got)
		}
	}
	// A payload whose store cannot be read, or names a store that does not exist, is recorded without one.
	consumer := &Consumer{DB: db, Group: group(), Logger: discard(), Now: time.Now, Consume: func(context.Context, []byte) error { return Malformed(errors.New("bad")) }}
	for _, payload := range []string{`not json`, `{"store_id":"` + uuid.NewString() + `"}`} {
		event := uuid.NewString()
		if !consumer.handle(ctx, event, []byte(payload)) {
			t.Fatal("not acknowledged")
		}
		if got := rows(t, db, consumer.Group, event); len(got) != 1 || got[0].Store != nil {
			t.Fatalf("%s: %+v", payload, got)
		}
	}
}

// CASE-TRANSIENT-RETRIED: a transient failure is neither recorded nor acknowledged, and the event goes
// through when it is delivered again.
func TestTransientFailureIsRetriedNotRecorded(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := context.Background()
	failures := []error{pgErr("08006"), context.DeadlineExceeded, pgErr("40001"), errors.New("upstream answered 503")}
	consumer := &Consumer{DB: db, Group: group(), Logger: discard(), Now: time.Now, Consume: func(context.Context, []byte) error {
		if len(failures) == 0 {
			return nil
		}
		err := failures[0]
		failures = failures[1:]
		return err
	}}
	event := uuid.NewString()
	for range 4 {
		if consumer.handle(ctx, event, []byte(`{}`)) {
			t.Fatal("a transient failure was acknowledged")
		}
	}
	if !consumer.handle(ctx, event, []byte(`{}`)) {
		t.Fatal("the redelivered event was not acknowledged")
	}
	if got := rows(t, db, consumer.Group, event); len(got) != 0 {
		t.Fatalf("a transient failure was quarantined: %+v", got)
	}
}

// CASE-STREAK: a run of different events that all fail "deterministically" points at the consumer, not
// at the events: after MaxStreak the consumer retries instead, and a success lets it quarantine again.
func TestQuarantineStreakFallsBackToRetry(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := context.Background()
	fail := true
	consumer := &Consumer{DB: db, Group: group(), Logger: discard(), Now: time.Now, Consume: func(context.Context, []byte) error {
		if fail {
			return pgErr("22P02")
		}
		return nil
	}}
	for i := range MaxStreak {
		if !consumer.handle(ctx, uuid.NewString(), []byte(`{}`)) {
			t.Fatalf("event %d was not quarantined", i)
		}
	}
	held := uuid.NewString()
	if consumer.handle(ctx, held, []byte(`{}`)) || len(rows(t, db, consumer.Group, held)) != 0 {
		t.Fatal("the consumer kept quarantining past the streak limit")
	}
	fail = false
	if !consumer.handle(ctx, held, []byte(`{}`)) {
		t.Fatal("the held event did not go through once the cause was gone")
	}
	fail = true
	again := uuid.NewString()
	if !consumer.handle(ctx, again, []byte(`{}`)) || len(rows(t, db, consumer.Group, again)) != 1 {
		t.Fatal("a success did not resume quarantining")
	}
}

// CASE-QUARANTINE-DOES-NOT-BLOCK: on a real Watermill topic, a group quarantines an event it cannot read
// and goes on to the store's next event; another group still processes the quarantined event.
func TestQuarantinedEventDoesNotBlockLaterEvents(t *testing.T) {
	db := roletest.SchemaOnly(t, pgtest.IsolatedPool(t))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	topic := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := eventbus.Initialize(ctx, db, topic); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, name := range []string{"watermill_" + topic, "watermill_offsets_" + topic} {
			if _, err := db.Exec(context.Background(), "DROP TABLE "+pgx.Identifier{name}.Sanitize()); err != nil {
				t.Error(err)
			}
		}
	})
	store := pgtest.Store(t, db)
	bad, good := uuid.NewString(), uuid.NewString()
	for _, e := range []struct{ id, body string }{
		{bad, `{"id":"` + bad + `","store_id":"` + store.String() + `","type":"order.created","time":"not a time"}`},
		{good, `{"id":"` + good + `","store_id":"` + store.String() + `","type":"order.created","time":"2026-11-27T10:00:00Z"}`},
	} {
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := eventbus.PublishTx(ctx, tx, topic, e.id, []byte(e.body), discard()); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	strict, lenient := &recorder{}, &recorder{}
	run := func(group string, seen *recorder, consume func([]byte) error) (*Consumer, context.CancelFunc, chan error) {
		runCtx, stop := context.WithCancel(ctx)
		c := &Consumer{DB: db, Topic: topic, Group: group, Logger: discard(), Now: time.Now, Consume: func(_ context.Context, raw []byte) error {
			var e struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(raw, &e)
			if err := consume(raw); err != nil {
				return err
			}
			seen.add(e.ID)
			return nil
		}}
		done := make(chan error, 1)
		go func() { done <- c.Run(runCtx) }()
		return c, stop, done
	}
	strictGroup, lenientGroup := group(), group()
	_, stopStrict, strictDone := run(strictGroup, strict, func(raw []byte) error {
		var e struct {
			Time time.Time `json:"time"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return Malformed(err)
		}
		return nil
	})
	_, stopLenient, lenientDone := run(lenientGroup, lenient, func([]byte) error { return nil })
	wait := func(r *recorder, want []string) {
		t.Helper()
		for ctx.Err() == nil {
			if got := r.list(); fmt.Sprint(got) == fmt.Sprint(want) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("processed %v, want %v", r.list(), want)
	}
	wait(strict, []string{good})
	wait(lenient, []string{bad, good})
	for _, stop := range []context.CancelFunc{stopStrict, stopLenient} {
		stop()
	}
	for _, done := range []chan error{strictDone, lenientDone} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if got := rows(t, db, strictGroup, bad); len(got) != 1 || got[0].Class != ClassMalformed || got[0].Store == nil || *got[0].Store != store {
		t.Fatalf("the strict group's quarantine: %+v", got)
	}
	var others int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM event_quarantine WHERE consumer=$1 OR event_id=$2`, lenientGroup, good).Scan(&others); err != nil || others != 0 {
		t.Fatalf("other quarantine rows: %d %v", others, err)
	}
}

// CASE-RETENTION: rows are kept 30 days, then deleted in batches; the count left per consumer is reported.
func TestQuarantineRetention(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for i, age := range []time.Duration{Keep + time.Hour, Keep + 48*time.Hour, Keep - time.Hour, time.Minute} {
		if _, err := db.Exec(ctx, `INSERT INTO event_quarantine(scope,consumer,event_id,class,error,payload_sha256,created_at) VALUES('platform','apps',$1,'malformed_payload','x',sha256('x'),$2)`, fmt.Sprint(i), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	var logged bytes.Buffer
	p := &Pruner{DB: db, Logger: slog.New(slog.NewTextHandler(&logged, nil)), Now: func() time.Time { return now }, Batch: 1}
	p.Run(ctx)
	var ids []string
	r, err := db.Query(ctx, `SELECT event_id FROM event_quarantine ORDER BY event_id`)
	if err != nil {
		t.Fatal(err)
	}
	if ids, err = pgx.CollectRows(r, pgx.RowTo[string]); err != nil || fmt.Sprint(ids) != "[2 3]" {
		t.Fatalf("kept %v %v", ids, err)
	}
	if out := logged.String(); !strings.Contains(out, `msg="event quarantine"`) || !strings.Contains(out, "consumer=apps") || !strings.Contains(out, "count=2") {
		t.Fatalf("log: %s", out)
	}
}

func TestSlowHandlerIsCutOffAndRetried(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := context.Background()
	consumer := &Consumer{
		DB:            db,
		Group:         group(),
		Logger:        discard(),
		Now:           time.Now,
		handleTimeout: 30 * time.Millisecond,
		Consume: func(ctx context.Context, _ []byte) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}
	event := uuid.NewString()
	done := make(chan bool, 1)
	go func() {
		done <- consumer.handle(ctx, event, []byte(`{}`))
	}()
	select {
	case ack := <-done:
		if ack {
			t.Fatal("cut-off handler was acknowledged")
		}
	case <-time.After(time.Second):
		t.Fatal("slow handler was not cut off within a second")
	}
	if got := rows(t, db, consumer.Group, event); len(got) != 0 {
		t.Fatalf("cut-off handler was quarantined: %+v", got)
	}
}

func TestHandleTimeoutStaysUnderIdleInTransactionDefault(t *testing.T) {
	if HandleTimeout+10*time.Second > platformdb.DefaultIdleInTransactionTimeout {
		t.Fatalf("HandleTimeout (%s) + 10s > DefaultIdleInTransactionTimeout (%s)", HandleTimeout, platformdb.DefaultIdleInTransactionTimeout)
	}
}
