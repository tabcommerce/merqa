package support

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestCapacityPolicy(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.PristinePool(t)
	s := New(pool, t.TempDir())
	c := CapacityChange{RetentionDays: 30, DailyUploadBytes: 5 << 20, IdempotencyKey: "shrink"}
	owner := uuid.New()
	token := strings.Repeat("a", 32)
	m, err := s.Send(ctx, token, Command{IdempotencyKey: "one", Text: "蓝牙耳机"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE commerce.support_messages SET created_at=now()-interval '40 days'; UPDATE commerce.support_conversations SET last_at=now()-interval '40 days'`); err != nil {
		t.Fatal(err)
	}
	impact, err := s.PreviewCapacity(ctx, c)
	if err != nil || impact.ExpiringMessages != 1 || impact.ExpiringConversations != 1 {
		t.Fatal(impact, err)
	}
	if _, err = s.ChangeCapacity(ctx, owner, c); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	c.ConfirmExpiry = true
	saved, err := s.ChangeCapacity(ctx, owner, c)
	if err != nil || saved.Version != 1 {
		t.Fatal(saved, err)
	}
	if replay, err := s.ChangeCapacity(ctx, owner, c); err != nil || replay != saved {
		t.Fatal(replay, err)
	}
	c.ExpectedVersion = 1
	c.RetentionDays = 365
	if _, err = s.ChangeCapacity(ctx, owner, c); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	c.IdempotencyKey = "longer"
	if _, err = s.ChangeCapacity(ctx, owner, c); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Read(ctx, m.Conversation.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if page, err := s.List(ctx, ListInput{Search: "耳机"}); err != nil || len(page.Items) != 0 {
		t.Fatal(page, err)
	}
	if _, err = s.Send(ctx, token, Command{Text: "蓝牙 耳机", IdempotencyKey: "two"}); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]int{"耳机": 1, "牙耳": 0, "蓝牙 耳机": 1} {
		if page, err := s.List(ctx, ListInput{Search: q}); err != nil || len(page.Items) != want {
			t.Fatal(q, page, err)
		}
	}
}

func TestCapacityQuota(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.PristinePool(t)
	s := New(pool, t.TempDir())
	if _, err := s.ChangeCapacity(ctx, uuid.New(), CapacityChange{RetentionDays: 90, DailyUploadBytes: 5 << 20, IdempotencyKey: "quota"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- New(pool, "").charge(ctx, 3<<20) }()
	}
	a, b := <-done, <-done
	if !(a == nil && errors.Is(b, ErrDailyQuota) || b == nil && errors.Is(a, ErrDailyQuota)) {
		t.Fatal(a, b)
	}
	if err := s.charge(ctx, 2<<20); err != nil {
		t.Fatal(err)
	}
	if err := s.charge(ctx, 1); !errors.Is(err, ErrDailyQuota) {
		t.Fatal(err)
	}
	if _, err := s.Send(ctx, strings.Repeat("a", 32), Command{Text: "hello", IdempotencyKey: "text"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	usage, err := s.Capacity(ctx)
	if err != nil || usage.UploadedBytes != 5<<20 || !usage.Warning || usage.TextBytes != 5 || len(usage.Days) != 1 {
		t.Fatal(usage, err)
	}
}

// pgx prepares repeated statements. Exercise searches past PostgreSQL's
// first five custom plans, including multiple matching messages per thread.
func TestCapacityRepeatedHanSearch(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.PristinePool(t)
	s := New(pool, t.TempDir())
	if _, err := pool.Exec(ctx, `
 INSERT INTO commerce.support_conversations(id,visitor_hash,version,last_at)
 SELECT md5(i::text)::uuid,sha256(convert_to(i::text,'UTF8')),5,now()-i*interval '1 second'
 FROM generate_series(1,500)i;
 INSERT INTO commerce.support_messages(conversation_id,seq,actor_kind,actor_id,action,body,client_key,digest)
 SELECT md5(i::text)::uuid,j,'guest',md5(i::text)::uuid,'message',
 CASE WHEN i%100=0 THEN '蓝牙耳机耳机' ELSE '耳 机 手机 送达' END,j::text,sha256('k')
 FROM generate_series(1,500)i CROSS JOIN generate_series(1,5)j;
 ANALYZE commerce.support_messages; ANALYZE commerce.support_conversations;`); err != nil {
		t.Fatal(err)
	}
	for run := range 8 {
		first, err := s.List(ctx, ListInput{Search: "耳机", Limit: 3})
		if err != nil || len(first.Items) != 3 || first.NextCursor == "" {
			t.Fatal(run, first, err)
		}
		second, err := s.List(ctx, ListInput{Search: "耳机", Limit: 3, Before: first.NextCursor})
		if err != nil || len(second.Items) != 2 || second.NextCursor != "" || !second.Items[0].LastAt.Before(first.Items[2].LastAt) {
			t.Fatal(run, second, err)
		}
	}
}
