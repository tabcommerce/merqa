package schedule

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/riverqueue/river"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/membudget"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/riverqueue"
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
	for _, query := range []string{
		`INSERT INTO commerce.exit_archives(request_id,requested_by,state)
		 SELECT gen_random_uuid(),id,'requested' FROM users WHERE email='timer@example.test'`,
		`INSERT INTO commerce.privacy_erasures(requested_by,email,retry_at,lease_token,lease_until)
		 SELECT id,'buyer@example.test',now(),gen_random_uuid(),now()+interval '300 milliseconds'
		 FROM users WHERE email='timer@example.test'`,
		`INSERT INTO product_feed_reclaims(object_id,file_hash,attempted_at)
		 VALUES(gen_random_uuid(),repeat('0',64),now()+interval '500 milliseconds')`,
	} {
		if _, err := db.Exec(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	archive := make(chan struct{})
	ran := make(chan error, 4)
	due := func(name, query string) Job {
		return Job{Name: name, Every: time.Minute, Timeout: time.Second, Run: func(ctx context.Context) {
			tag, err := db.Exec(ctx, query)
			if err == nil && tag.RowsAffected() != 1 {
				t.Errorf("%s ran early or more than once", name)
			}
			ran <- err
		}}
	}
	jobs := []Job{
		{Name: "store_exit_archives", Every: time.Minute, Timeout: 55 * time.Minute, Run: func(ctx context.Context) { close(archive); <-ctx.Done() }},
		due("privacy_erasures", `DELETE FROM commerce.privacy_erasures WHERE lease_until<=now() AND retry_at<=now()`),
		due("product_feeds", `DELETE FROM product_feed_reclaims WHERE attempted_at<=now()`),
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
	select {
	case <-archive:
	case <-ctx.Done():
		t.Fatal("archive was never admitted")
	}
	for range 4 {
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

// A claim can lose a lock repeatedly while the same overdue head stays visible.
// New work with a different timestamp must still bypass the local cooldown.
func TestDirectDeadlineBackoffSurvivesHints(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		head := now.Add(-time.Minute)
		calls := 0
		j := Job{Name: "privacy_erasures", Every: time.Minute, Timeout: time.Minute, Run: func(context.Context) { calls++ }}
		turn := j.deadlineTurn(func(context.Context) (pgtype.Timestamptz, error) {
			return pgtype.Timestamptz{Time: head, Valid: true}, nil
		})
		for i := 1; i <= 3; i++ {
			for range 2 {
				if next, err := turn(t.Context()); err != nil || !next.Equal(time.Now().Add(time.Minute)) || calls != i {
					t.Fatalf("round %d, calls %d, next %v: %v", i, calls, next, err)
				}
			}
			if i < 3 {
				time.Sleep(time.Minute)
			}
		}
		head = now
		if _, err := turn(t.Context()); err != nil || calls != 4 {
			t.Fatal("new due head delayed", calls, err)
		}
	})
}

func TestDirectDeadlineTurnsDuringLongArchive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		timer := wake.New(0)
		start := time.Now()
		done := false
		archive := Job{Name: "store_exit_archives", Every: time.Minute, Timeout: 55 * time.Minute, Run: func(ctx context.Context) {
			<-ctx.Done()
			done = true
		}}
		archiveTurn := archive.deadlineTurn(func(context.Context) (pgtype.Timestamptz, error) {
			if done {
				return pgtype.Timestamptz{}, pgx.ErrNoRows
			}
			return pgtype.Timestamptz{Time: start, Valid: true}, nil
		})
		if err := timer.RegisterWork(archive.Name, archiveTurn); err != nil {
			t.Fatal(err)
		}
		runs := 0
		due := start.Add(7 * time.Minute)
		other := Job{Name: "privacy_erasures", Every: time.Minute, Timeout: time.Minute, Run: func(context.Context) {
			if !time.Now().Equal(due) {
				t.Errorf("ran at %v, due %v", time.Now(), due)
			}
			runs++
			due = due.Add(16 * time.Minute)
		}}
		if err := timer.RegisterWork(other.Name, other.deadlineTurn(func(context.Context) (pgtype.Timestamptz, error) {
			return pgtype.Timestamptz{Time: due, Valid: true}, nil
		})); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go timer.Run(ctx)
		synctest.Wait()
		time.Sleep(54 * time.Minute)
		synctest.Wait()
		if done || runs != 3 {
			t.Fatal("overlapping dispatch failed", done, runs)
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if !done || runs != 4 {
			t.Fatal("deadline or archive timeout missed", done, runs)
		}
	})
}

func TestDirectDeadlineSources(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	q := sqlc.New(db)
	at := time.Now().UTC().Truncate(time.Second)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name string, read deadlineQuery, want time.Time) {
		t.Helper()
		got, err := wake.DueTime(read(t.Context()))
		if err != nil || !got.Equal(want) {
			t.Fatalf("%s: deadline %v, want %v: %v", name, got, want, err)
		}
	}
	check("idle archive", q.NextExitArchiveDeadline, time.Time{})
	check("idle feed", q.NextFeedDeadline, time.Time{})
	check("idle erasure", q.NextPrivacyErasureDeadline, time.Time{})
	check("idle unsubscribe", q.NextUnsubscribeDeadline, time.Time{})
	exec(`WITH owner AS (
	    INSERT INTO users(email,name,password_hash) VALUES('owner@example.test','Owner','fixture') RETURNING id
	  )
	  INSERT INTO commerce.exit_archives(request_id,requested_by,state,generation,lease_until)
	  SELECT gen_random_uuid(),id,'building',gen_random_uuid(),$1 FROM owner`, at.Add(time.Minute))
	exec(`INSERT INTO commerce.exit_archive_objects(generation,name,bytes,sha256,gc_after)
	  SELECT generation,'manifest.json',1,sha256('x'),$1 FROM commerce.exit_archives`, at)
	check("held generation", q.NextExitArchiveDeadline, at.Add(time.Minute))
	exec(`UPDATE commerce.exit_archives SET generation=gen_random_uuid()`)
	check("unheld generation", q.NextExitArchiveDeadline, at)
	exec(`INSERT INTO product_feed_links(destination,market_id,language,token_hash,sealed_token)
	  VALUES ('google','us','en',sha256('test'),'x')`)
	exec(`INSERT INTO store_job_status(job,last_run_at,consecutive_failures,last_error)
	  VALUES ('product_feeds',$1,9,'network'),('oneclick_unsubscribes',$1,3,'unreachable')`, at)
	check("feed failure ceiling", q.NextFeedDeadline, at.Add(15*time.Minute))
	exec(`INSERT INTO product_feed_reclaims(object_id,file_hash,attempted_at) VALUES(gen_random_uuid(),repeat('0',64),$1)`, at)
	check("reclaim during cooldown", q.NextFeedDeadline, at)
	exec(`INSERT INTO oneclick_unsubscribes(kind,token_hash,sealed,next_attempt_at) VALUES('reviews',sha256('test'),'x',$1)`, at)
	check("unsubscribe cooldown", q.NextUnsubscribeDeadline, at.Add(40*time.Second))
}

// A split worker has no access to the Web pool's local commit tracer. Wait for
// the initial empty query before writing through a different connection.
func TestSplitWorkerWakesOwnerRequests(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	timer := wake.New(0)
	listening := make(chan struct{})
	stopped := make(chan error, 1)
	go func() { stopped <- wake.ListenWork(ctx, db, timer.NotifyWork, func() { close(listening) }) }()
	select {
	case <-listening:
	case err := <-stopped:
		t.Fatal(err)
	}
	defer func() { stop(); <-stopped }()
	scanned := make(chan struct{})
	started := make(chan struct{})
	q := sqlc.New(db)
	first := true
	job := Job{Name: "store_exit_archives", Every: time.Minute, Timeout: time.Minute, Run: func(inner context.Context) {
		close(started)
		<-inner.Done()
	}}
	if err := timer.RegisterWork(job.Name, job.deadlineTurn(func(ctx context.Context) (pgtype.Timestamptz, error) {
		due, err := q.NextExitArchiveDeadline(ctx)
		if first {
			first = false
			if !errors.Is(err, pgx.ErrNoRows) {
				t.Errorf("expected empty startup scan: %v", err)
			}
			close(scanned)
		}
		return due, err
	})); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = timer.Run(ctx) }()
	defer func() { stop(); <-done }()
	select {
	case <-scanned:
	case <-ctx.Done():
		t.Fatal("worker startup timed out")
	}
	if _, err := db.Exec(ctx, `WITH owner AS (
	    INSERT INTO users(email,name,password_hash) VALUES('owner@example.test','Owner','fixture') RETURNING id
	  )
	  INSERT INTO commerce.exit_archives(request_id,requested_by,state)
	  SELECT gen_random_uuid(),id,'requested' FROM owner`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("split worker missed the archive commit")
	}
}

// A failed key publication logs and returns normally. Until the first key is
// available the storefront cannot enqueue anything to wake this job.
func TestOneClickRepublishesAfterIdleFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		timer := wake.New(0)
		calls := 0
		job := Job{Name: "oneclick_unsubscribes", Every: 10 * time.Second, Timeout: time.Minute,
			Run: func(context.Context) { calls++ }}
		if err := timer.RegisterWork(job.Name, job.deadlineTurn(func(context.Context) (pgtype.Timestamptz, error) {
			return pgtype.Timestamptz{}, pgx.ErrNoRows
		})); err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		go timer.Run(ctx)
		synctest.Wait()
		for i := 1; i <= 3; i++ {
			timer.NotifyWork()
			synctest.Wait()
			if calls != i {
				t.Fatalf("sweep %d: got %d publication attempts", i, calls)
			}
			time.Sleep(wake.SafetyInterval)
			synctest.Wait()
		}
	})
}
