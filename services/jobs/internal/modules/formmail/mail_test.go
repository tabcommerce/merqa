package formmail

import (
	"context"
	"testing"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/pgtest"
)

type sender struct{ calls int }

func (s *sender) Send(_ context.Context, _ email.Config, m email.Message) (email.Result, error) {
	s.calls++
	if len(m.To) != 1 || m.To[0] != "merchant@example.com" {
		panic("unexpected recipient")
	}
	return email.Result{Status: "accepted"}, nil
}
func TestNotificationSentAtMostOncePerSubmission(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	q := sqlc.New(db)
	mock := &sender{}
	worker := Worker{DB: db, Sender: mock}
	_, err := db.Exec(ctx, `INSERT INTO commerce.forms(id,title,handle,status,fields,notify_emails,create_key,create_digest) VALUES (9,'Contact','contact','active','[]','{merchant@example.com}','key','digest')`)
	if err != nil {
		t.Fatal(err)
	}
	const insert = `SELECT commerce.submit_form(9,'[]','{}','','en','')`
	var id int64
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.QueryRow(ctx, insert).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var count int
	const jobs = `SELECT count(*) FROM river_job WHERE kind='formmail' AND queue='notifications' AND (args->>'submission_id')::bigint=$1`
	if err = tx.QueryRow(ctx, jobs, id).Scan(&count); err != nil || count != 1 {
		t.Fatal("enqueue", count, err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(ctx, jobs, id).Scan(&count); err != nil || count != 0 {
		t.Fatal("rollback left job", count, err)
	}
	cfg := email.Config{Provider: "smtp", From: "shop@example.com"}
	if err = worker.deliver(ctx, q, id, cfg); err != nil || mock.calls != 0 {
		t.Fatal("rollback", err)
	}
	if err = db.QueryRow(ctx, insert).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = worker.deliver(ctx, q, id, cfg); err != nil {
			t.Fatal(err)
		}
	}
	if mock.calls != 1 {
		t.Fatal(mock.calls)
	}
}

// R1: a team address that bounced permanently is left out; a complaint does not remove a team address.
func TestNotificationLeavesOutBouncedTeamAddresses(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	mock := &sender{}
	worker := Worker{DB: db, Sender: mock}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.forms(id,title,handle,status,fields,notify_emails,create_key,create_digest) VALUES (9,'Contact','contact','active','[]','{merchant@example.com,Gone@example.com}','key','digest');
INSERT INTO email_suppressions(address,reason) VALUES ('gone@example.com','bounced'),('merchant@example.com','complained')`); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.QueryRow(ctx, `SELECT commerce.submit_form(9,'[]','{}','','en','')`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := worker.deliver(ctx, sqlc.New(db), id, email.Config{Provider: "smtp", From: "shop@example.com"}); err != nil || mock.calls != 1 {
		t.Fatal(mock.calls, err)
	}
}
