package support

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestDutyPause(t *testing.T) {
	db := pgtest.PristinePool(t)
	pgtest.Store(t, db)
	s, ctx, owner := New(db, t.TempDir()), t.Context(), uuid.New()
	visitor := strings.Repeat("m", 32)
	th, err := s.Send(ctx, visitor, Command{Text: "customer", IdempotencyKey: "in"})
	if err != nil {
		t.Fatal(err)
	}
	pause := DutyCommand{Paused: true, ExpectedVersion: 0, IdempotencyKey: "stop"}
	p, err := s.SetDuty(ctx, owner, pause)
	if err != nil || !p.Paused || p.Version != 1 {
		t.Fatal(p, err)
	}
	if _, err = s.SetDuty(ctx, owner, DutyCommand{IdempotencyKey: "stop"}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if page, err := s.List(ctx, ListInput{Pending: true}); err != nil || len(page.Items) != 0 {
		t.Fatal(page, err)
	}
	if page, err := s.List(ctx, ListInput{Search: "customer"}); err != nil || len(page.Items) != 1 {
		t.Fatal(page, err)
	}
	cmd := Command{Action: "reply", Text: "bot", ExpectedVersion: 1, IdempotencyKey: "reply"}
	bot := Actor{"bot", uuid.New()}
	if _, err = s.Act(ctx, th.Conversation.ID, bot, cmd); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err = s.SetDuty(ctx, owner, DutyCommand{ExpectedVersion: 1, IdempotencyKey: "go"}); err != nil {
		t.Fatal(err)
	}
	if replay, e := s.SetDuty(ctx, owner, pause); e != nil || replay != p {
		t.Fatal(replay, e)
	}
	if _, err = s.Act(ctx, th.Conversation.ID, bot, cmd); err != nil {
		t.Fatal(err)
	}
}

func TestDutyAlerts(t *testing.T) {
	db := pgtest.PristinePool(t)
	pgtest.Store(t, db)
	s, ctx := New(db, t.TempDir()), t.Context()
	visitor := strings.Repeat("a", 32)
	th, err := s.Send(ctx, visitor, Command{Text: "guest", IdempotencyKey: "first"})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := db.Exec(ctx, q, args...); e != nil {
			t.Fatal(e)
		}
	}
	token := uuid.New()
	exec(`WITH issuer AS (INSERT INTO users(email,name,password_hash) VALUES('duty@example.test','owner','test') RETURNING id),
 owner AS (INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM issuer RETURNING user_id)
 INSERT INTO integration_tokens(id,user_id,name,token_hash,scopes,created_at,expires_at,quota_window)
 SELECT $1,user_id,'bot',sha256('t'),ARRAY['support.read','support.reply'],now(),now()+interval '5 minutes',now() FROM owner`, token)
	if err = s.RecordSync(ctx, token); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE commerce.support_waiting SET since=now()-interval '1 hour'`)
	exec(`UPDATE commerce.support_duty_tokens SET last_sync_at=now()-interval '1 hour'`)
	if _, err = s.Send(ctx, visitor, Command{Text: "again", IdempotencyKey: "second"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.CheckDuty(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	d, err := s.Duty(ctx)
	if err != nil || d.Overdue != 1 || len(d.Waiting) != 1 || d.Waiting[0].ConversationID != th.Conversation.ID || len(d.Bots) != 1 || !d.Bots[0].Stale || !d.Bots[0].Expiring {
		t.Fatal(d, err)
	}
	var alerts int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action LIKE 'support.%'`).Scan(&alerts); err != nil || alerts != 3 {
		t.Fatal(alerts, err)
	}
	if err = s.RecordSync(ctx, token); err != nil {
		t.Fatal(err)
	}
	if err = s.Erase(ctx, visitor); err != nil {
		t.Fatal(err)
	}
	d, err = s.Duty(ctx)
	if err != nil || d.Overdue != 0 || len(d.Waiting) != 0 || len(d.Bots) != 1 || d.Bots[0].Stale {
		t.Fatal(d, err)
	}
	// Resuming expiry monitoring after a rotation must not depend on
	// the prior warning's marker. A paused inbox still warns on expiry.
	if _, err = s.SetDuty(ctx, uuid.New(), DutyCommand{Paused: true, IdempotencyKey: "pause"}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE commerce.support_duty_tokens SET last_sync_at=now()-interval '1 hour'`)
	exec(`UPDATE integration_tokens SET expires_at=now()+interval '2 minutes'`)
	if err = s.CheckDuty(ctx, nil); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE integration_tokens SET expires_at=now()`)
	for range 2 {
		if err = s.CheckDuty(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	d, err = s.Duty(ctx)
	if err != nil || len(d.Bots) != 1 || d.Bots[0].Expiring || !d.Bots[0].Expired {
		t.Fatal(d, err)
	}
	if err = db.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action LIKE 'support.%'`).Scan(&alerts); err != nil || alerts != 5 {
		t.Fatal(alerts, err)
	}
	exec("UPDATE integration_tokens SET revoked_at=now()")
	if d, err = s.Duty(ctx); err != nil || len(d.Bots) != 0 {
		t.Fatal(d, err)
	}
}
