package support

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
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
