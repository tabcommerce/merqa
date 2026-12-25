package support

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/pgtest"
)

func TestSupportConversation(t *testing.T) {
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	s := New(db, t.TempDir())
	ctx := t.Context()
	token := strings.Repeat("a", 32)
	msg := Command{Text: "Hello 店主", IdempotencyKey: "first"}
	th, err := s.Send(ctx, token, msg)
	if err != nil || !th.Conversation.NeedsReply || len(th.Messages) != 1 {
		t.Fatal(th, err)
	}
	id := th.Conversation.ID
	if _, err := s.Send(ctx, token, msg); err != nil {
		t.Fatal(err)
	}
	msg.Text = "different"
	if _, err := s.Send(ctx, token, msg); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	bot, staff := Actor{"bot", uuid.New()}, Actor{"staff", uuid.New()}
	act := func(a Actor, op string, v int64, want error) {
		t.Helper()
		c := Command{Action: op, ExpectedVersion: v, IdempotencyKey: op + string(rune('A'+v))}
		if op == "reply" {
			c.Text = "answer"
		}
		if _, err := s.Act(ctx, id, a, c); !errors.Is(err, want) {
			t.Fatal(op, err)
		}
	}
	act(staff, "takeover", 1, nil)
	act(bot, "reply", 2, ErrConflict)
	act(staff, "release", 2, nil)
	act(bot, "reply", 1, ErrConflict)
	act(bot, "reply", 3, nil)
	act(bot, "reply", 3, nil)
	act(bot, "reply", 4, ErrConflict)
}

func TestConcurrentReplies(t *testing.T) {
	pool := pgtest.PristinePool(t)
	s := New(pool, t.TempDir())
	ctx := t.Context()
	token := strings.Repeat("b", 32)
	th, err := s.Send(ctx, token, Command{Text: "question", IdempotencyKey: "ask"})
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, kind := range []string{"staff", "bot"} {
		go func() {
			_, err := s.Act(ctx, th.Conversation.ID, Actor{Kind: kind, ID: uuid.New()}, Command{Action: "reply", Text: kind, ExpectedVersion: 1, IdempotencyKey: "reply"})
			results <- err
		}()
	}
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, ErrConflict) || b == nil && errors.Is(a, ErrConflict)) {
		t.Fatal(a, b)
	}
	res, err := s.Visit(ctx, token, 1)
	if err != nil || len(res.Messages) != 1 || res.Messages[0].Actor != "store" {
		t.Fatal(res, err)
	}
}

func TestSupportRetention(t *testing.T) {
	pool := pgtest.PristinePool(t)
	pgtest.Store(t, pool)
	ctx := t.Context()
	for _, key := range []string{"MERQA_MANAGED_MEDIA", "SUPPORT_S3_ENDPOINT", "SUPPORT_S3_BUCKET", "SUPPORT_S3_REGION", "SUPPORT_S3_ACCESS_KEY_ID", "SUPPORT_S3_SECRET_ACCESS_KEY"} {
		t.Setenv(key, "")
	}
	s := New(pool, t.TempDir())
	token := strings.Repeat("b", 32)
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	msg := Command{Text: "receipt", IdempotencyKey: "picture", Name: "photo.png", Data: photo.Bytes()}
	th, err := s.Send(ctx, token, msg)
	if err != nil {
		t.Fatal(err)
	}
	id := th.Messages[0].File.ID
	t.Setenv("SUPPORT_S3_REGION", "incomplete")
	if again, err := s.Send(ctx, token, msg); err != nil || again.Messages[0].File.ID != id {
		t.Fatalf("retry touched storage: %v", err)
	}
	t.Setenv("SUPPORT_S3_REGION", "")
	if _, err = s.Download(ctx, strings.Repeat("c", 32), id); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	store, err := s.files(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Erase(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, err = s.File(ctx, th.Conversation.ID, id); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	t.Setenv("SUPPORT_S3_REGION", "incomplete")
	if err = s.Cleanup(ctx); err == nil {
		t.Fatal("missing storage failure")
	}
	t.Setenv("SUPPORT_S3_REGION", "")
	if _, err = pool.Exec(ctx, `UPDATE commerce.support_files SET retry_at=now()`); err != nil {
		t.Fatal(err)
	}
	if err = s.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Get(ctx, id); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	th, err = s.Send(ctx, token, msg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE commerce.support_files SET expires_at=now(); UPDATE commerce.support_messages SET created_at=now()-interval '91 days'; UPDATE commerce.support_conversations SET last_at=now()-interval '91 days'`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Read(ctx, th.Conversation.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if page, err := s.List(ctx, ListInput{Search: "receipt"}); err != nil || len(page.Items) != 0 {
		t.Fatal(page, err)
	}
	if err = s.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM commerce.support_conversations)+(SELECT count(*) FROM commerce.support_files)+(SELECT count(*) FROM commerce.support_messages)`).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestInboxSignal(t *testing.T) {
	pool := pgtest.Pool(t)
	pgtest.Store(t, pool)
	s := New(pool, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	visitor := strings.Repeat("j", 64)
	thread, err := s.Send(ctx, visitor, Command{Text: "hi", IdempotencyKey: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	changes, stop, err := s.Watch(ctx, thread.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if _, err = s.Send(ctx, strings.Repeat("b", 64), Command{Text: "not mine", IdempotencyKey: "new"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changes:
		t.Fatal("another conversation woke visitor")
	case <-time.After(50 * time.Millisecond):
	}
	if _, err = s.Act(ctx, thread.Conversation.ID, Actor{"bot", uuid.New()}, Command{Action: "reply", Text: "ok", ExpectedVersion: 1, IdempotencyKey: "done"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changes:
	case <-ctx.Done():
		t.Fatal("lost notification")
	}
}

func TestOrderContext(t *testing.T) {
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	s := New(db, t.TempDir())
	_, err := db.Exec(ctx, "INSERT INTO commerce.customers(id,email) VALUES (71,'test@example.org'),(72,'test2@example.org');INSERT INTO commerce.orders(id,customer_id) VALUES (91,71)")
	if err != nil {
		t.Fatal(err)
	}
	visitor := strings.Repeat("x", 64)
	cmd := Command{Text: "about order", IdempotencyKey: "context", OrderID: 91}
	for _, id := range []int64{0, 72} {
		cmd.CustomerID = id
		if _, err = s.Send(ctx, visitor, cmd); !errors.Is(err, ErrForbidden) {
			t.Fatalf("unowned order %d: %v", id, err)
		}
	}
	cmd.CustomerID = 71
	th, err := s.Send(ctx, visitor, cmd)
	if err != nil || len(th.Messages) != 1 || th.Messages[0].OrderID != "" || th.Messages[0].CustomerID != "" {
		t.Fatal(th, err)
	}
	read, err := s.Read(ctx, th.Conversation.ID, 0)
	if err != nil || len(read.Messages) != 1 || read.Messages[0].OrderID != "91" || read.Messages[0].CustomerID != "71" {
		t.Fatal(read, err)
	}
}

func TestWatchUsesStorePoolHooks(t *testing.T) {
	pool := pgtest.Pool(t)
	cfg := pool.Config()
	cfg.MinConns = 0
	cfg.MaxConns = 1
	var checks atomic.Int32
	cfg.PrepareConn = func(_ context.Context, _ *pgx.Conn) (bool, error) {
		checks.Add(1)
		return true, nil
	}
	scoped, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer scoped.Close()
	s := New(scoped, t.TempDir())
	for range 3 {
		_, stop, err := s.Watch(t.Context(), uuid.New())
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
	}
	if checks.Load() != 1 {
		t.Fatalf("pool admissions for three watchers = %d", checks.Load())
	}
	var shared <-chan struct{}
	for range 100 {
		snapshot, release, err := s.WatchAvailability(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		_, changed, err := snapshot()
		if err != nil || changed == nil || shared != nil && shared != changed {
			t.Fatalf("availability snapshot: %v", err)
		}
		shared = changed
	}
	if checks.Load() != 2 {
		t.Fatalf("expected one LISTEN and one settings read, got %d admissions", checks.Load())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := scoped.Ping(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestActivityOrdering(t *testing.T) {
	pool := pgtest.Pool(t)
	pgtest.Store(t, pool)
	s := New(pool, t.TempDir())
	ctx := t.Context()
	seed, err := s.Send(ctx, strings.Repeat("p", 64), Command{Text: "earlier", IdempotencyKey: "a"})
	if err != nil {
		t.Fatal(err)
	}
	// A previously committed watermark must survive clock changes.
	if _, err := pool.Exec(ctx, "UPDATE commerce.support_conversations SET last_at=clock_timestamp()+interval '2 seconds' WHERE id=$1", seed.Conversation.ID); err != nil {
		t.Fatal(err)
	}
	first, err := s.List(ctx, ListInput{Activity: true})
	if err != nil || first.NextCursor == "" {
		t.Fatal(err)
	}
	next, err := s.Send(ctx, strings.Repeat("q", 64), Command{Text: "later", IdempotencyKey: "b"})
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.List(ctx, ListInput{Activity: true, Since: first.NextCursor})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != next.Conversation.ID {
		t.Fatalf("lost activity after cursor: %v, %v", page, err)
	}
}

func TestRecheckOrderBeforeAppend(t *testing.T) {
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	s := New(db, t.TempDir())
	guest := strings.Repeat("m", 64)
	_, err := db.Exec(ctx, "INSERT INTO commerce.customers(id,email) VALUES (71,'test@example.org'),(72,'test2@example.org');INSERT INTO commerce.orders(id,customer_id) VALUES (91,71)")
	if err != nil {
		t.Fatal(err)
	}
	th, err := s.Send(ctx, guest, Command{Text: "start", IdempotencyKey: "1"})
	if err != nil {
		t.Fatal(err)
	}
	// Hold the visitor lock until the writer has completed its preflight.
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT id FROM commerce.support_conversations WHERE id=$1 FOR UPDATE", th.Conversation.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, e := s.Send(ctx, guest, Command{Text: "order", IdempotencyKey: "2", CustomerID: 71, OrderID: 91})
		done <- e
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var blocked bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))").Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no waiting writer")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err = tx.Exec(ctx, "UPDATE commerce.orders SET customer_id=72 WHERE id=91"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if e := <-done; !errors.Is(e, ErrForbidden) {
		t.Fatalf("reassigned order accepted: %v", e)
	}
}

func TestAvailabilityReleasesIdleListener(t *testing.T) {
	s := New(pgtest.Pool(t), t.TempDir())
	for range 2 {
		snapshot, release, err := s.WatchAvailability(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		_, changed, err := snapshot()
		if err != nil || changed == nil {
			release()
			t.Fatalf("snapshot: %v", err)
		}
		release()
		release()
		if _, _, err := snapshot(); err != ErrBusy {
			t.Fatal("released reader still active", err)
		}
	}
}
