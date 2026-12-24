package support

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestSupportRecord(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	s := New(db, t.TempDir())
	guest := strings.Repeat("Q", 32)
	in := Command{Text: "Help", IdempotencyKey: "message", Origin: &Origin{ProductID: "999", VariantID: "456", Language: "en-CA", Market: "CA"}}
	th, err := s.Send(ctx, guest, in)
	if err != nil {
		t.Fatal(err)
	}
	id := th.Conversation.ID
	in.Origin.ProductID = "1000"
	if _, err := s.Send(ctx, guest, in); !errors.Is(err, ErrConflict) {
		t.Fatal("origin changed", err)
	}
	actor := Actor{"bot", uuid.New()}
	change := RecordUpdate{SourceSeq: 1, ExpectedVersion: 1, IdempotencyKey: "edit", RecordFields: RecordFields{Reason: "size", Tags: []string{"priority"}, Summary: "Question", Task: "Check inventory", Owner: "Alex", DueAt: time.Now().UTC().Add(time.Hour).Format(time.RFC3339), Status: "open"}}
	if err := s.SaveRecord(ctx, id, actor, change); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveRecord(ctx, id, actor, change); err != nil {
		t.Fatal(err)
	}
	change.Summary = "different"
	if err := s.SaveRecord(ctx, id, actor, change); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	record, err := s.Record(ctx, id)
	if err != nil || record.Revision != 1 || record.Summary != "Question" || record.UnverifiedOrigin == nil || record.UnverifiedOrigin.ProductID != "999" || record.Owner != "Alex" {
		t.Fatal(record, err)
	}
	f := Lookup{ProductID: "999", Market: "CA", Tag: "priority", Status: "open", Reason: "size"}
	if p, err := s.Lookup(ctx, f); err != nil || len(p.Items) != 1 {
		t.Fatal(p, err)
	}
	f.Status = "overdue"
	if p, err := s.Lookup(ctx, f); err != nil || len(p.Items) != 0 {
		t.Fatal(p, err)
	}
	if err := s.Erase(ctx, guest); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Record(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestSupportRecordExpiry(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	s := New(db, t.TempDir())
	token := uuid.NewString()
	th, err := s.Send(ctx, token, Command{Text: "Before", IdempotencyKey: "ask", Origin: &Origin{ProductID: "5"}})
	if err != nil {
		t.Fatal(err)
	}
	id := th.Conversation.ID
	change := RecordUpdate{SourceSeq: 1, ExpectedVersion: 1, IdempotencyKey: "note", RecordFields: RecordFields{Summary: "Private handover", Reason: "size"}}
	a := Actor{"staff", uuid.New()}
	if err := s.SaveRecord(ctx, id, a, change); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Send(ctx, token, Command{Text: "More", IdempotencyKey: "more"}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `UPDATE commerce.support_messages SET created_at=now()-interval '91 days' WHERE conversation_id=$1 AND seq=1`, id); err != nil {
		t.Fatal(err)
	}
	rec, err := s.Record(ctx, id)
	if err != nil || rec.Revision != 0 || rec.UnverifiedOrigin != nil || rec.Summary != "" {
		t.Fatal(rec, err)
	}
	if page, err := s.Lookup(ctx, Lookup{Reason: "size"}); err != nil || len(page.Items) > 0 {
		t.Fatal(page, err)
	}
	change.ExpectedVersion = 2
	if err := s.SaveRecord(ctx, id, a, change); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted expired source", err)
	}
	change.SourceSeq = 2
	change.Summary = "new"
	if err := s.SaveRecord(ctx, id, a, change); err != nil {
		t.Fatal(err)
	}
	if rec, err := s.Record(ctx, id); err != nil || rec.Summary != "new" {
		t.Fatal(rec, err)
	}
}

func TestSupportReport(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	s := New(db, t.TempDir())
	// One suppressed day followed by a cohort of five. One case crossed midnight.
	_, err := db.Exec(ctx, `WITH threads AS (
 INSERT INTO commerce.support_conversations(visitor_hash,version,resolved)
 SELECT decode(lpad(i::text,64,'0'),'hex'),3,true FROM generate_series(1,6) i RETURNING id,visitor_hash
 )
 INSERT INTO commerce.support_messages(conversation_id,seq,actor_kind,actor_id,action,body,client_key,digest,created_at)
 SELECT id,n,CASE WHEN n=1 THEN 'guest' ELSE 'staff' END, id,
 (ARRAY['message','reply','resolve'])[n], 'private',n::text,visitor_hash,
 ((now() AT TIME ZONE 'UTC')::date-2)::timestamp AT TIME ZONE 'UTC'
 +CASE get_byte(visitor_hash,31) WHEN 1 THEN interval '-1 day' WHEN 2 THEN interval '23 hours 59 minutes 30 seconds' ELSE interval '0' END
 +(n-1)*interval '1 minute'
 FROM threads CROSS JOIN generate_series(1,3) n`)
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if err := s.Rollup(ctx); err != nil {
			t.Fatal(err)
		}
	}
	out, err := s.Report(ctx, 30)
	if err != nil || len(out.Daily) != 1 {
		t.Fatal(out, err)
	}
	v, d := out.Retained, out.Daily[0]
	if v.Inquiries != 6 || v.Resolved != 6 || v.MeanFirstReplySeconds == nil || *v.MeanFirstReplySeconds != 60 || v.MeanHandlingSeconds == nil || *v.MeanHandlingSeconds != 120 || *v.UnresolvedRate != 0 {
		t.Fatal(v)
	}
	if d.Inquiries != 5 || d.Resolved != 4 || d.Replied != 4 || *d.UnresolvedRate != 0.2 {
		t.Fatal(d)
	}
	if _, err = db.Exec(ctx, `DELETE FROM commerce.support_conversations`); err != nil {
		t.Fatal(err)
	}
	if err = s.Rollup(ctx); err != nil {
		t.Fatal(err)
	}
	out, err = s.Report(ctx, 30)
	if err != nil || out.Retained.Inquiries != 0 || len(out.Daily) != 1 || out.Daily[0].Inquiries != 5 {
		t.Fatal(out, err)
	}
	if _, err = db.Exec(ctx, `UPDATE commerce.support_daily SET day=day-500`); err != nil {
		t.Fatal(err)
	}
	if err = s.Rollup(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM commerce.support_daily`).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestSupportOperationInputs(t *testing.T) {
	for _, v := range []Origin{{}, {ProductID: "0"}, {Market: "Bad!"}, {ProductID: "12", VariantID: "-1"}, {VariantID: "4"}, {ProductID: "01"}, {ProductID: "9223372036854775808"}} {
		if v.valid() {
			t.Fatalf("accepted %v", v)
		}
	}
	for _, r := range []RecordFields{{Tags: []string{"a", "a"}}, {Summary: strings.Repeat("a", 2049)}, {Reason: "text!"}, {Status: "done"}, {Task: "help"}} {
		if _, err := (RecordUpdate{RecordFields: r, SourceSeq: 1, ExpectedVersion: 1, IdempotencyKey: "k"}).validate(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %v", r)
		}
	}
}
