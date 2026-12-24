package supportwake

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/domain/support"
)

func TestResumePendingWake(t *testing.T) {
	s, pool, token := fixture(t)
	ctx := t.Context()
	inbox := support.New(pool, t.TempDir())
	owner := uuid.New()
	if _, _, e := s.Subscribe(ctx, token, Grok, "https://example.org/opaque", "routine-key", 0); e != nil {
		t.Fatal(e)
	}
	if _, e := inbox.SetDuty(ctx, owner, support.DutyCommand{Paused: true, IdempotencyKey: "pause"}); e != nil {
		t.Fatal(e)
	}
	if _, e := pool.Exec(ctx, `INSERT INTO commerce.support_conversations(visitor_hash,needs_reply) VALUES(sha256('guest'),true)`); e != nil {
		t.Fatal(e)
	}
	calls := 0
	s.http.Transport = stubTransport(func(r *http.Request) (*http.Response, error) { calls++; return reply(200, ""), nil })
	if err := s.Run(ctx); err != nil || calls != 0 {
		t.Fatal(err, calls)
	}
	if _, e := inbox.SetDuty(ctx, owner, support.DutyCommand{ExpectedVersion: 1, IdempotencyKey: "resume"}); e != nil {
		t.Fatal(e)
	}
	if err := s.Run(ctx); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
}
