package supportwake

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/domain/support"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func fixture(t *testing.T) (*Service, *pgxpool.Pool, uuid.UUID) {
	t.Helper()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	token := uuid.New()
	_, err := db.Exec(t.Context(), `WITH issuer AS (
      INSERT INTO users(email,name,password_hash) VALUES('wake@example.test','owner','test') RETURNING id
    ),owner AS (
      INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM issuer RETURNING user_id
    )
    INSERT INTO integration_tokens(id,user_id,name,token_hash,scopes,created_at,expires_at,quota_window)
    SELECT $1,user_id,'bot',sha256(gen_random_uuid()::text::bytea),ARRAY['support.read'],now(),now()+interval '30 days',now() FROM owner`, token)
	if err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return New(db, key), db, token
}

func TestWakeQueue(t *testing.T) {
	s, db, token := fixture(t)
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	id, _, err := s.Subscribe(ctx, token, Grok, "https://example.org/opaque", "routine-key", 0)
	if err != nil {
		t.Fatal(err)
	}
	var sealed []byte
	if err := db.QueryRow(ctx, "SELECT target FROM commerce.support_wake").Scan(&sealed); err != nil || bytes.Contains(sealed, []byte("opaque")) || bytes.Contains(sealed, []byte("routine-key")) {
		t.Fatal("unsealed target", err)
	}
	if err = s.Unsubscribe(ctx, uuid.New(), id); err != nil {
		t.Fatal(err)
	}
	var first []byte
	calls := 0
	s.http.Transport = stubTransport(func(r *http.Request) (*http.Response, error) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		calls++
		switch calls {
		case 1:
			first = data
			return reply(503, ""), nil
		case 2:
			if !bytes.Equal(data, first) {
				t.Fatal("retry changed body")
			}
			exec("UPDATE commerce.support_conversations SET version=version+1")
		case 3:
			if bytes.Equal(data, first) {
				t.Fatal("reused event")
			}
		default:
			t.Fatal("unexpected outbound request")
		}
		return reply(200, ""), nil
	})
	run := func(want int) {
		t.Helper()
		if err := s.Run(ctx); err != nil || calls != want {
			t.Fatalf("calls %d want %d err %v", calls, want, err)
		}
	}
	force := func() { exec("UPDATE commerce.support_wake SET due_at=now() WHERE due_at IS NOT NULL") }
	run(0)
	exec("INSERT INTO commerce.support_conversations(visitor_hash,needs_reply) VALUES(sha256('guest'),true)")
	exec("UPDATE commerce.support_conversations SET version=version+1")
	run(1)
	run(1)
	force()
	run(2)
	force()
	run(3)
	exec("UPDATE commerce.support_conversations SET version=version+1")
	exec("UPDATE commerce.support_conversations SET mode='human'")
	force()
	run(3)
	exec("UPDATE commerce.support_conversations SET version=version+1")
	force()
	run(3)
	exec("UPDATE commerce.support_conversations SET mode='bot'")
	exec("UPDATE memberships SET suspended_at=now()")
	force()
	run(3)
	exec("UPDATE memberships SET suspended_at=NULL")
	exec("UPDATE integration_tokens SET scopes=ARRAY['orders.read']")
	exec("UPDATE integration_tokens SET scopes=ARRAY['support.read']")
	exec("UPDATE commerce.support_conversations SET version=version+1")
	force()
	run(3)
}

func TestWakeVerification(t *testing.T) {
	s, db, token := fixture(t)
	ctx := t.Context()
	calls := 0
	s.http.Transport = stubTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var req struct {
			Challenge string `json:"challenge"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if calls == 1 {
			return reply(200, "{}"), nil
		}
		raw, _ := json.Marshal(req)
		return reply(200, string(raw)), nil
	})
	url := "https://example.org/callback"
	secret := "whsec_" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{21}, 32))
	if _, _, err := s.Subscribe(ctx, uuid.New(), Dot, url, secret, 0); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	if _, _, err := s.Subscribe(ctx, token, Dot, url, secret, 0); !errors.Is(err, ErrChallenge) {
		t.Fatal(err)
	}
	for range 2 {
		id, expiry, err := s.Subscribe(ctx, token, Dot, url, secret, time.Hour)
		if err != nil || time.Until(expiry) > time.Hour || time.Until(expiry) < 59*time.Minute || id != DotID(token, url) {
			t.Fatal(id, expiry, err)
		}
	}
	if calls != 2 {
		t.Fatal("challenge not cached")
	}
	if _, err := db.Exec(ctx, "UPDATE commerce.support_wake SET expires_at=now()"); err != nil {
		t.Fatal(err)
	}
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.support_wake").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// A rotation on the same URL has the same public subscription ID, but
// acknowledgements from its previous receiver must lose their lease.
func TestWakeRotationAndRevocation(t *testing.T) {
	s, db, token := fixture(t)
	ctx := t.Context()
	register := func(secret string) uuid.UUID {
		t.Helper()
		id, _, err := s.Subscribe(ctx, token, Grok, "https://example.org/receiver", secret, 0)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if _, err := db.Exec(ctx, "INSERT INTO commerce.support_conversations(visitor_hash,needs_reply) VALUES(sha256('guest'),true)"); err != nil {
		t.Fatal(err)
	}
	first := register("old-key")
	calls := 0
	s.http.Transport = stubTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			if register("new-key") != first {
				t.Fatal("changed ID")
			}
			return reply(410, ""), nil
		}
		if calls != 2 || r.Header.Get("Authorization") != "Bearer new-key" {
			t.Fatal("stale receiver")
		}
		return reply(200, ""), nil
	})
	if err := s.Run(ctx); err != nil || calls != 2 {
		t.Fatal("rotation lost pending signal", calls, err)
	}
	if _, err := db.Exec(ctx, `UPDATE integration_tokens SET scopes=ARRAY['orders.read']; UPDATE integration_tokens SET scopes=ARRAY['support.read']`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.support_wake").Scan(&n); err != nil || n != 0 {
		t.Fatal("revoked grant restored without a fresh registration", n, err)
	}
}

func TestVisitorWakeAndTakeover(t *testing.T) {
	s, pool, token := fixture(t)
	ctx := t.Context()
	inbox := support.New(pool, t.TempDir())
	if _, _, err := s.Subscribe(ctx, token, Grok, "https://example.org/opaque", "routine-key", 0); err != nil {
		t.Fatal(err)
	}
	calls := 0
	s.http.Transport = stubTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		payload, err := io.ReadAll(r.Body)
		if err != nil || bytes.Contains(payload, []byte("confidential")) {
			t.Fatal("invalid wake payload", err)
		}
		return reply(200, ""), nil
	})
	run := func(want int) {
		t.Helper()
		if _, err := pool.Exec(ctx, "UPDATE commerce.support_wake SET due_at=now() WHERE due_at IS NOT NULL"); err != nil {
			t.Fatal(err)
		}
		if err := s.Run(ctx); err != nil || calls != want {
			t.Fatal(err, calls, want)
		}
	}
	run(0)
	visitor := uuid.NewString()
	send := func() {
		t.Helper()
		if _, err := inbox.Send(ctx, visitor, support.Command{Text: "confidential", IdempotencyKey: uuid.NewString()}); err != nil {
			t.Fatal(err)
		}
	}
	send()
	send()
	run(1)
	page, err := inbox.List(ctx, support.ListInput{Pending: true})
	if err != nil || len(page.Items) != 1 {
		t.Fatal(page, err)
	}
	id := page.Items[0].ID
	staff := support.Actor{Kind: "staff", ID: uuid.New()}
	act := func(op string, version int64) {
		t.Helper()
		if _, err := inbox.Act(ctx, id, staff, support.Command{Action: op, ExpectedVersion: version, IdempotencyKey: op}); err != nil {
			t.Fatal(err)
		}
	}
	act("takeover", 2)
	send()
	run(1)
	act("release", 4)
	run(2)
	if _, err = inbox.Act(ctx, id, support.Actor{Kind: "bot", ID: token}, support.Command{Action: "reply", Text: "answer", ExpectedVersion: 5, IdempotencyKey: "reply"}); err != nil {
		t.Fatal(err)
	}
	run(2)
	thread, err := inbox.Visit(ctx, visitor, 2)
	if err != nil || len(thread.Messages) != 2 || thread.Messages[1].Text != "answer" || thread.Messages[1].Actor != "store" {
		t.Fatal(err, thread)
	}
}
