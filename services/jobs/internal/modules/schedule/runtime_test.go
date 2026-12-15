package schedule

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"tabcommerce.io/platform/riverqueue"

	"tabcommerce.io/platform/membudget"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/wake"
)

// Use the production deadline query and River worker. Another sweep is stuck
// until shutdown; no request or local wake follows startup.
func TestDurableDeadlinesWhileMaintenanceIsBusy(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := uuid.New()
	_, err := db.Exec(t.Context(), `INSERT INTO commerce.payment_outbox(event_id,topic,business_key,body,due_at)
 VALUES($1,'payment.recheck','timer','fact',now()+interval '200 milliseconds')`, id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(t.Context(), `WITH owner AS (
  INSERT INTO users(email,name,password_hash) VALUES('timer@example.test','Timer','fixture') RETURNING id
 ), app AS (
  INSERT INTO application_installations(id,creator_id,name,topics,desired_state,revision,created_at,updated_at)
  SELECT gen_random_uuid(),id,'Timer','{order.created}','active',1,now(),now() FROM owner RETURNING id
 )
 INSERT INTO app_event_deliveries(event_id,application_id,revision,topic,body,state,next_attempt_at,deadline_at)
 SELECT $1,id,1,'order.created','{}','pending',now()+interval '400 milliseconds',now()+interval '1 minute' FROM app`, id)
	if err != nil {
		t.Fatal(err)
	}
	s := New(db, slog.New(slog.DiscardHandler))
	ran := make(chan error, 2)
	jobs := []Job{
		{Name: "archive_fixture", Every: time.Minute, Timeout: time.Minute, Run: func(ctx context.Context) { <-ctx.Done() }},
		{Name: "payment_outbox", Every: time.Second, Timeout: time.Second, Run: func(ctx context.Context) {
			tag, err := db.Exec(ctx, "DELETE FROM commerce.payment_outbox WHERE event_id=$1 AND due_at<=now()", id)
			if tag.RowsAffected() != 1 && err == nil {
				t.Error("refund worker ran outside its due window")
			}
			ran <- err
		}},
		{Name: "application_events", Every: time.Second, Timeout: time.Second, Run: func(ctx context.Context) {
			tag, err := db.Exec(ctx, "UPDATE app_event_deliveries SET state='accepted' WHERE event_id=$1 AND state='pending' AND next_attempt_at<=now()", id)
			if tag.RowsAffected() != 1 && err == nil {
				t.Error("delivery ran outside its due window")
			}
			ran <- err
		}},
	}
	client, err := s.RuntimeClient(jobs, nil)
	if err != nil {
		t.Fatal(err)
	}
	timer := wake.New(0)
	if err := s.RegisterRuntime(timer, jobs, client); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = timer.Run(ctx) }()
	defer func() { cancel(); <-stopped; _ = client.Stop(t.Context()) }()
	for range 2 {
		select {
		case err := <-ran:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("durable work missed its deadline while maintenance was active")
		}
	}
}

func TestIdleRuntimeProcessesExternalRiverInsert(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ran := make(chan struct{}, 1)
	s := New(db, slog.New(slog.DiscardHandler))
	jobs := []Job{{Name: "payment_outbox", Every: time.Second, Timeout: time.Second, Run: func(context.Context) { ran <- struct{}{} }}}
	client, err := s.RuntimeClient(jobs, nil)
	if err != nil {
		t.Fatal(err)
	}
	timer := wake.New(0)
	if err = s.RegisterRuntime(timer, jobs, client); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = timer.Run(ctx) }()
	defer func() { cancel(); <-done; _ = client.Stop(t.Context()) }()
	listening := make(chan struct{})
	stopped := make(chan error, 1)
	go func() { stopped <- wake.ListenWork(ctx, db, timer.NotifyWork, func() { close(listening) }) }()
	select {
	case <-listening:
	case err := <-stopped:
		t.Fatal(err)
	}
	defer func() { cancel(); <-stopped }()
	// Observe from an independent connection so that checking readiness
	// cannot overwrite the worker's last statement or wake its scheduler.
	observer, err := pgx.Connect(ctx, db.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close(ctx)
	timeout, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	for {
		var idle bool
		err = observer.QueryRow(timeout, `SELECT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND state='idle' AND query LIKE '%FROM river_job WHERE state IN%')`).Scan(&idle)
		if err != nil {
			t.Fatal(err)
		}
		if idle {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	producer, err := riverqueue.New(db, &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = producer.Insert(ctx, Args{Name: "payment_outbox"}, riverqueue.PeriodicOptions())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ran:
	case <-time.After(time.Second):
		t.Fatal("external River insert missed dispatch deadline")
	}
}

// A second committed webhook with a new deadline must not inherit the
// previous sweep's retry interval.
func TestNewDeliveryDoesNotWaitForPreviousSweepInterval(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	_, err := db.Exec(t.Context(), `WITH owner AS (
  INSERT INTO users(email,name,password_hash) VALUES('timer@example.test','Timer','fixture') RETURNING id
 ) INSERT INTO application_installations(id,creator_id,name,topics,desired_state,revision,created_at,updated_at)
  SELECT gen_random_uuid(),id,'Timer','{order.created}','active',1,now(),now() FROM owner`)
	if err != nil {
		t.Fatal(err)
	}
	ran := make(chan error, 2)
	s := New(db, slog.New(slog.DiscardHandler))
	jobs := []Job{{Name: "application_events", Every: 15 * time.Second, Timeout: time.Second, Run: func(ctx context.Context) {
		_, err := db.Exec(ctx, "UPDATE app_event_deliveries SET state='accepted' WHERE state='pending'")
		ran <- err
	}}}
	client, err := s.RuntimeClient(jobs, nil)
	if err != nil {
		t.Fatal(err)
	}
	timer := wake.New(0)
	if err = s.RegisterRuntime(timer, jobs, client); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = timer.Run(ctx) }()
	defer func() { cancel(); <-done; _ = client.Stop(t.Context()) }()
	listening := make(chan struct{})
	stopped := make(chan error, 1)
	go func() { stopped <- wake.ListenWork(ctx, db, timer.NotifyWork, func() { close(listening) }) }()
	select {
	case <-listening:
	case err := <-stopped:
		t.Fatal(err)
	}
	defer func() { cancel(); <-stopped }()
	for turn := range 2 {
		_, err = db.Exec(ctx, `INSERT INTO app_event_deliveries(event_id,application_id,revision,topic,body,state,next_attempt_at,deadline_at)
 SELECT gen_random_uuid(),id,1,'order.created','{}','pending',now(),now()+interval '1 minute' FROM application_installations`)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-ran:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			var state string
			_ = db.QueryRow(ctx, `SELECT json_build_array((select json_agg(row(j.id,j.kind,j.state,j.errors)) from river_job j),(select json_agg(row(d.state,d.next_attempt_at)) from app_event_deliveries d))::text`).Scan(&state)
			t.Fatalf("webhook %d missed its committed deadline: %s", turn+1, state)
		}
	}
}

func TestBusyStoreDefersArchiveButNotPayment(t *testing.T) {
	b := membudget.New(256<<20, 2)
	membudget.Install(b)
	defer membudget.Install(nil)
	release, _ := b.Acquire(t.Context(), 100<<20, membudget.Customer, time.Second)
	defer release()
	ran := false
	task := Job{Name: "store_exit_archives", Timeout: time.Millisecond, Run: func(context.Context) { ran = true }}
	ctx, cancel := context.WithTimeout(t.Context(), task.Timeout)
	defer cancel()
	if task.runBudgeted(ctx) == nil || ran {
		t.Fatal("archive bypassed admission")
	}
	task.Name = "payment_outbox"
	if task.runBudgeted(t.Context()) != nil || !ran {
		t.Fatal("payment blocked by memory queue")
	}
}
