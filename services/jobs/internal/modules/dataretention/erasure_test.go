package dataretention

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/modules/reviews"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

type erasureRow struct {
	State, Email       string
	Leased, Due        bool
	ReviewAfter        int64
	Attempts           int
	Scanned, Completed bool
	Customer           *int64
}

func readErasure(t *testing.T, db *pgxpool.Pool, id uuid.UUID) erasureRow {
	t.Helper()
	var e erasureRow
	err := db.QueryRow(t.Context(), `SELECT state,email,lease_token IS NOT NULL,retry_at<=now(),review_after,attempts,
		scanned_at IS NOT NULL,completed_at IS NOT NULL,customer_id FROM commerce.privacy_erasures WHERE id=$1`, id).
		Scan(&e.State, &e.Email, &e.Leased, &e.Due, &e.ReviewAfter, &e.Attempts, &e.Scanned, &e.Completed, &e.Customer)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// erasureFixture creates fixtures in both stores: a generated
// archive with one recorded volume, and reviews written under the subject's
// email (one with approved media, a store reply, a moderation receipt and a
// pending Woo projection) next to a stranger's review.
func erasureFixture(t *testing.T) (db, jobs *pgxpool.Pool, store, other, source, reviewSource uuid.UUID) {
	t.Helper()
	// A database of its own: the worker claims the due request of any store, and the role's
	// grants are committed.
	db = pgtest.FreshDB(t)
	if err := riverqueue.Migrate(t.Context(), db, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(t.Context(), db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	store, other, source = pgtest.Store(t, db), pgtest.Store(t, db), uuid.New()
	ctx := t.Context()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	reviewSource = uuid.New()
	{
		exec(`WITH slot AS (INSERT INTO commerce.exit_archives(request_id,requested_by,state,generation,manifest_sha256,archive_files,archive_bytes,ready_at,expires_at) VALUES (gen_random_uuid(), gen_random_uuid(), 'ready', gen_random_uuid(), sha256('archive'::bytea), 1, 7, now(), now()+interval '1 day') RETURNING generation)
			INSERT INTO commerce.exit_archive_objects(generation,name,bytes,sha256,gc_after) SELECT generation,'manifest.json',7,sha256('archive'::bytea),now() FROM slot`)
		exec(`INSERT INTO commerce.review_records(source_id,id,product_id,import_key,rating,body,title,author,author_email,verified,status) VALUES ($1, 21, 1, 'k21', 5, 'loved it', 'Great', 'Sub Ject', ' Subject@Example.TEST ', true, 'approved'), ($1, 23, 1, NULL, 4, 'fine', '', 'Sub', 'subject@example.test', false, 'unapproved'), ($1, 24, 1, NULL, 3, 'theirs', '', 'Else', 'else@example.test', false, 'approved')`, reviewSource)
		exec(`INSERT INTO commerce.review_records(source_id,id,product_id,parent_id,rating,body,author,merchant_reply,status) VALUES ($1, 22, 1, 21, 0, 'Thanks, Sub', 'Staff', true, 'approved')`, reviewSource)
		// The subject also replied, under their email, to the stranger's review.
		exec(`INSERT INTO commerce.review_records(source_id,id,product_id,parent_id,rating,body,author,author_email,status) VALUES ($1, 25, 1, 24, 0, 'Same here', 'Sub Ject', 'SUBJECT@example.test', 'approved')`, reviewSource)
		exec(`INSERT INTO commerce.review_moderation_receipts(source_id,review_id,operation_key,fingerprint,result) VALUES ($1, 21, 'approve', sha256('a'::bytea), '{"author":"Sub Ject"}')`, reviewSource)
		exec(`INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state,actual_bytes,actual_sha256,approved_version) VALUES ($1, 21, gen_random_uuid(), gen_random_uuid(), 'image/png', 10, sha256('src'::bytea), now()-interval '64 minutes', now()-interval '1 hour', 'ready', 6, sha256('clean'::bytea), 1)`, reviewSource)
		exec(`INSERT INTO merchant_media_usage(allocated_bytes) VALUES (6)`)
		// The subject's account (wishlist, two sessions, an unused sign-in code) next to another
		// customer's, and the same customer ID confirmed by a different Woo source.
		exec(`INSERT INTO customer_account_bindings(source_id,customer_id,wishlist) VALUES ($1, 9007199254740993, '{7,42}'), ($1, 17, '{91}'), ($2, 9007199254740993, '{5}')`, source, reviewSource)
		exec(`INSERT INTO customer_account_sessions(source_id,customer_id,session_hash,address_hash,expires_at) VALUES ($1, 9007199254740993, sha256('a'::bytea), sha256('subject'::bytea), now()+interval '1 day'), ($1, 9007199254740993, sha256('b'::bytea), sha256('subject'::bytea), now()+interval '1 day'), ($1, 17, sha256('c'::bytea), sha256('else'::bytea), now()+interval '1 day'), ($2, 9007199254740993, sha256('d'::bytea), sha256('other'::bytea), now()+interval '1 day')`, source, reviewSource)
		exec(`INSERT INTO customer_signin_codes(source_id,address_hash,code_hash,customer_id,issued_at,attempts_left) VALUES ($1, sha256('subject'::bytea), sha256('code'::bytea), 9007199254740993, now(), 5), ($1, sha256('else'::bytea), sha256('code'::bytea), 17, now(), 5), ($2, sha256('other'::bytea), sha256('code'::bytea), 9007199254740993, now(), 5)`, source, reviewSource)
		// Checkout recovery keeps the email in the clear: an open cart and a finished one of the subject, and a stranger's.
		exec(`INSERT INTO commerce.recovery_generations(source_id,session_hash,email,lines,state,created_at,mutated_at,expires_at) VALUES ($1, sha256('s1'::bytea), ' Subject@Example.TEST', '[{"product_id":1,"quantity":2}]', 'active', now(), now(), now()+interval '30 days'), ($1, NULL, 'subject@example.test', '[]', 'converted', now(), now(), now()+interval '30 days'), ($1, sha256('s3'::bytea), 'else@example.test', '[]', 'active', now(), now(), now()+interval '30 days')`, source)
	}
	jobs = roletest.Committed(t, db, "../../../../../db/roles/jobs.sql", "erasure_jobs_")
	return
}

func TestErasureRequestResumesAndCompletesAfterPrivateCopiesAreGone(t *testing.T) {
	db, jobs, store, _, source, reviewSource := erasureFixture(t)
	ctx := t.Context()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	var id uuid.UUID
	if err := db.QueryRow(ctx, `INSERT INTO commerce.privacy_erasures(requested_by,email,customer_source_id,customer_id) VALUES (gen_random_uuid(), 'subject@example.test', $1, 9007199254740993) RETURNING id`, source).Scan(&id); err != nil {
		t.Fatal(err)
	}
	worker := &Erasures{DB: jobs, Logger: slog.New(slog.DiscardHandler)}
	q := sqlc.New(jobs)

	// A worker withdraws the archive and dies holding its lease.
	dead := uuid.New()
	if claim, err := q.ClaimPrivacyErasure(ctx, sqlc.ClaimPrivacyErasureParams{Token: dead, LeaseSeconds: 120}); err != nil || claim.ID != id || claim.StoreID != store {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	if step, err := worker.step(ctx, store, id, dead); err != nil || step != erasureAdvanced {
		t.Fatalf("step: %v %v", step, err)
	}
	interrupted := readErasure(t, db, id)
	if interrupted.State != "reviews" {
		t.Fatalf("committed progress: %+v", interrupted)
	}
	if claimed, err := worker.RunOne(ctx); claimed || err != nil {
		t.Fatalf("a leased request was claimed again: %t %v", claimed, err)
	}
	exec(`UPDATE commerce.privacy_erasures SET lease_until=now()-interval '1 second' WHERE id=$1`, id)
	if step, err := worker.step(ctx, store, id, dead); err != nil || step != erasureLost {
		t.Fatalf("a step ran on an expired lease: %v %v", step, err)
	}
	live := uuid.New()
	if _, err := q.ClaimPrivacyErasure(ctx, sqlc.ClaimPrivacyErasureParams{Token: live, LeaseSeconds: 120}); err != nil {
		t.Fatal(err)
	}
	if step, err := worker.step(ctx, store, id, dead); err != nil || step != erasureLost || readErasure(t, db, id).ReviewAfter != interrupted.ReviewAfter {
		t.Fatalf("the replaced worker advanced the request: %v %v", step, err)
	}
	// The successor continues after the committed cursor and begins the reviews scan.
	if step, err := worker.step(ctx, store, id, live); err != nil || step != erasureAdvanced {
		t.Fatalf("resumed step: %v %v", step, err)
	}
	if err := q.ReleasePrivacyErasure(ctx, sqlc.ReleasePrivacyErasureParams{ID: id, Token: live}); err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		exec(`UPDATE commerce.privacy_erasures SET retry_at=now() WHERE id=$1 AND state<>'completed'`, id)
		for {
			claimed, err := worker.RunOne(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !claimed {
				return
			}
		}
	}
	run()

	purging := readErasure(t, db, id)
	if purging.State != "purging" || !purging.Scanned || purging.Completed || purging.Leased || purging.Due || purging.Attempts != 0 || purging.Email != "subject@example.test" {
		t.Fatalf("after the scan: %+v", purging)
	}
	{
		const want = "withdrawn erasure"
		var got string
		if err := db.QueryRow(ctx, `SELECT state||' '||reason FROM commerce.exit_archives`).Scan(&got); err != nil || got != want {
			t.Fatalf("archive after erasure: %q want %q: %v", got, want, err)
		}
	}
	// The subject's reviews keep nothing but an expired private draft; their dependents are gone.
	var blank, replies, receipts, strangers, peers int
	if err := db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM commerce.review_records WHERE id IN (21,23) AND draft_expires_at<=now() AND (body,title,author,author_email,rating,status)=('','','','',0,'unapproved')
			AND import_key IS NULL AND NOT verified),
		(SELECT count(*) FROM commerce.review_records WHERE parent_id IS NOT NULL),
		(SELECT count(*) FROM commerce.review_moderation_receipts),
		(SELECT count(*) FROM commerce.review_records WHERE id=24 AND draft_expires_at IS NULL AND (body,author_email,status)=('theirs','else@example.test','approved')),
		(SELECT count(*) FROM commerce.review_records WHERE draft_expires_at IS NULL AND source_id=$1)`, reviewSource).
		Scan(&blank, &replies, &receipts, &strangers, &peers); err != nil || blank != 2 || replies+receipts != 0 || strangers != 1 || peers != 1 {
		t.Fatalf("reviews: blank=%d replies=%d receipts=%d stranger=%d other store=%d: %v", blank, replies, receipts, strangers, peers, err)
	}

	// The subject's account, sessions, wishlist and sign-in code under the source that confirmed the
	// customer are gone, and every checkout recovery under the email. Nobody else's are.
	for _, tc := range []struct {
		what, count string
		s           uuid.UUID
		want        int
	}{
		{"subject binding", `SELECT count(*) FROM customer_account_bindings WHERE source_id=$1 AND customer_id=9007199254740993`, store, 0},
		{"subject sessions and codes", `SELECT (SELECT count(*) FROM customer_account_sessions WHERE source_id=$1 AND customer_id=9007199254740993)+
			(SELECT count(*) FROM customer_signin_codes WHERE source_id=$1 AND customer_id=9007199254740993)`, store, 0},
		{"other accounts", `SELECT (SELECT count(*) FROM customer_account_bindings WHERE (source_id,customer_id)<>($1,9007199254740993) AND wishlist<>'{}')+
			(SELECT count(*) FROM customer_account_sessions)+(SELECT count(*) FROM customer_signin_codes)`, store, 6},
		{"subject recovery", `SELECT count(*) FROM commerce.recovery_generations WHERE $1::uuid IS NOT NULL AND email<>'else@example.test'`, store, 0},
		{"stranger recovery", `SELECT count(*) FROM commerce.recovery_generations WHERE source_id=$1 AND email='else@example.test' AND state='active'`, store, 1},
	} {
		var n int
		if err := db.QueryRow(ctx, tc.count, source).Scan(&n); err != nil || n != tc.want {
			t.Fatalf("%s: %d want %d: %v", tc.what, n, tc.want, err)
		}
	}

	// Rows are gone; a volume recorded before the scan ended and an erased review's media are not.
	run()
	if got := readErasure(t, db, id); got.State != "purging" || got.Attempts != 0 {
		t.Fatalf("completed while private copies remained: %+v", got)
	}
	// The volume's deletion is confirmed (Archiver.CleanupOne). One recorded after the scan is not this request's.
	exec(`DELETE FROM commerce.exit_archive_objects`)
	exec(`INSERT INTO commerce.exit_archive_objects(generation,name,bytes,sha256,gc_after) VALUES (gen_random_uuid(), 'manifest.json', 7, sha256('later'::bytea), now())`)
	run()
	if got := readErasure(t, db, id); got.State != "purging" {
		t.Fatalf("completed while an erased review's media remained: %+v", got)
	}
	// The review cleanup releases the media's storage and, once the objects' deletion is recorded, removes the drafts.
	reaper := reviews.MediaWorker{DB: jobs}
	reap := func() {
		t.Helper()
		for {
			more, err := reaper.ReapBuyerDraft(ctx, store)
			if err != nil {
				t.Fatal(err)
			}
			if !more {
				return
			}
		}
	}
	reap()
	var used int64
	var canceled int
	if err := db.QueryRow(ctx, `SELECT m.allocated_bytes,(SELECT count(*) FROM commerce.review_media_uploads u WHERE u.state='canceled' AND u.approved_version=0)
		FROM merchant_media_usage m`).Scan(&used, &canceled); err != nil || used != 0 || canceled != 1 {
		t.Fatalf("erased review media: allocated=%d canceled=%d %v", used, canceled, err)
	}
	run()
	if got := readErasure(t, db, id); got.State != "purging" {
		t.Fatalf("completed before the media objects were deleted: %+v", got)
	}
	// A volume recorded at the very end of the scan is still this request's to wait for.
	last := uuid.New()
	exec(`INSERT INTO commerce.exit_archive_objects(generation,name,bytes,sha256,gc_after,recorded_at) SELECT $2, 'manifest.json', 7, sha256('last'::bytea), now(), scanned_at FROM commerce.privacy_erasures WHERE id=$1`, id, last)
	exec(`UPDATE commerce.review_media_uploads SET staging_cleaned=true,output_cleaned=true WHERE state='canceled'`)
	reap()
	run()
	if got := readErasure(t, db, id); got.State != "purging" {
		t.Fatalf("completed while a volume recorded before the scan ended remained: %+v", got)
	}
	exec(`DELETE FROM commerce.exit_archive_objects WHERE generation=$1`, last)
	run()

	done := readErasure(t, db, id)
	if done.State != "completed" || !done.Completed || done.Email != "" || done.Customer != nil || done.Leased || done.Attempts != 0 {
		t.Fatalf("completed request: %+v", done)
	}
	var drafts, peerDrafts int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM commerce.review_records WHERE id<>24),(SELECT count(*) FROM commerce.review_records WHERE draft_expires_at IS NOT NULL)`).Scan(&drafts, &peerDrafts); err != nil || drafts+peerDrafts != 0 {
		t.Fatalf("review rows left: %d, other store drafts: %d: %v", drafts, peerDrafts, err)
	}
	if claimed, err := worker.RunOne(ctx); claimed || err != nil {
		t.Fatalf("a completed request was claimed: %t %v", claimed, err)
	}
}

// An edition without the App Data eraser never reports such a store erased.
func TestErasureMatchesAccountsByCustomerAndRecoveriesByEmail(t *testing.T) {
	db, jobs, store, _, source, _ := erasureFixture(t)
	ctx := t.Context()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(stmt string) (n int) {
		t.Helper()
		if err := db.QueryRow(ctx, stmt, source).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return
	}
	const account = `SELECT (SELECT count(*) FROM customer_account_bindings WHERE source_id=$1 AND customer_id=9007199254740993)+
		(SELECT count(*) FROM customer_account_sessions WHERE source_id=$1 AND customer_id=9007199254740993)+
		(SELECT count(*) FROM customer_signin_codes WHERE source_id=$1 AND customer_id=9007199254740993)`
	const recoveries = `SELECT count(*) FROM commerce.recovery_generations WHERE $1::uuid IS NOT NULL AND lower(btrim(email))='subject@example.test'`
	exec(`INSERT INTO commerce.recovery_generations(source_id,email,lines,state,created_at,mutated_at,expires_at) SELECT $1, 'subject@example.test', '[]', 'expired', now(), now(), now()+interval '30 days' FROM generate_series(1,298)`, source)
	worker := &Erasures{DB: jobs, Logger: slog.New(slog.DiscardHandler)}
	request := func(email string, customer any) (id, token uuid.UUID) {
		t.Helper()
		// Start at the step under test: the earlier ones are covered above.
		if err := db.QueryRow(ctx, `INSERT INTO commerce.privacy_erasures(requested_by,email,customer_source_id,customer_id,state) VALUES (gen_random_uuid(), $1, CASE WHEN $3::bigint IS NOT NULL THEN $2::uuid END, $3, 'accounts') RETURNING id`, email, source, customer).Scan(&id); err != nil {
			t.Fatal(err)
		}
		token = uuid.New()
		if claim, err := sqlc.New(jobs).ClaimPrivacyErasure(ctx, sqlc.ClaimPrivacyErasureParams{Token: token, LeaseSeconds: 120}); err != nil || claim.ID != id {
			t.Fatalf("claim: %+v %v", claim, err)
		}
		return
	}
	step := func(id, token uuid.UUID) string {
		t.Helper()
		if got, err := worker.step(ctx, store, id, token); err != nil || got != erasureAdvanced {
			t.Fatalf("step: %v %v", got, err)
		}
		return readErasure(t, db, id).State
	}

	byEmail, token := request("subject@example.test", nil)
	if state := step(byEmail, token); state != "accounts" || count(recoveries) != 44 || count(account) != 4 {
		t.Fatalf("first window: state=%s recoveries=%d account=%d", state, count(recoveries), count(account))
	}
	var archive string
	if err := db.QueryRow(ctx, `SELECT state||' '||reason FROM commerce.exit_archives`).Scan(&archive); err != nil || archive != "withdrawn erasure" {
		t.Fatalf("archive after the first window: %q %v", archive, err)
	}
	if state := step(byEmail, token); state != "purging" || count(recoveries) != 0 || count(account) != 4 {
		t.Fatalf("an email erased an account it cannot name: state=%s recoveries=%d account=%d", state, count(recoveries), count(account))
	}

	exec(`INSERT INTO commerce.recovery_generations(source_id,email,lines,state,created_at,mutated_at,expires_at) VALUES ($1, 'subject@example.test', '[]', 'expired', now(), now(), now()+interval '30 days')`, source)
	byCustomer, token := request("", int64(9007199254740993))
	if state := step(byCustomer, token); state != "purging" || count(account) != 0 || count(recoveries) != 1 {
		t.Fatalf("a customer ID erased recoveries it cannot name: state=%s account=%d recoveries=%d", state, count(account), count(recoveries))
	}
}

func TestErasureKeepsRecoveryWhoseEmailChangesAndContinues(t *testing.T) {
	db := pgtest.FreshDB(t)
	if err := riverqueue.Migrate(t.Context(), db, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(t.Context(), db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	store, source := pgtest.Store(t, db), uuid.New()
	jobs := roletest.Committed(t, db, "../../../../../db/roles/jobs.sql", "erasure_race_")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const subject = "subject@example.test"
	const replacement = "someone-else@example.test"
	changed := uuid.MustParse("00000001-0000-0000-0000-000000000000")
	_, err := db.Exec(ctx, `INSERT INTO commerce.recovery_generations(source_id,id,session_hash,email,lines,state,created_at,mutated_at,expires_at) SELECT $1, rpad(lpad(to_hex(n),8,'0'),32,'0')::uuid, CASE WHEN n=1 THEN sha256('capture'::bytea) END, ' Subject@Example.TEST ', '[]', CASE WHEN n=1 THEN 'active' ELSE 'expired' END, now(), now(), now()+interval '30 days'
		FROM generate_series(1,$2::integer) n`, source, erasureRecoveryWindow+1)
	if err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	if err := db.QueryRow(ctx, `INSERT INTO commerce.privacy_erasures(requested_by,email,state) VALUES (gen_random_uuid(), $1, 'accounts') RETURNING id`, subject).Scan(&id); err != nil {
		t.Fatal(err)
	}
	token := uuid.New()
	if claim, err := sqlc.New(jobs).ClaimPrivacyErasure(ctx, sqlc.ClaimPrivacyErasureParams{Token: token, LeaseSeconds: 120}); err != nil || claim.ID != id {
		t.Fatalf("claim: %+v %v", claim, err)
	}

	// Capture refreshes the email on the same generation. Hold the update until
	// PostgreSQL confirms that the erasure selected the old version and is waiting.
	writer, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(context.Background())
	if _, err := writer.Exec(ctx, `UPDATE commerce.recovery_generations SET email=$3,version=version+1
		WHERE (source_id,id)=($1,$2)`, source, changed, replacement); err != nil {
		t.Fatal(err)
	}
	worker := &Erasures{DB: jobs}
	first := make(chan error, 1)
	go func() {
		_, err := worker.step(ctx, store, id, token)
		first <- err
	}()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var waiting bool
		if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_stat_activity WHERE $1::integer=ANY(pg_blocking_pids(pid)))`, int32(writer.Conn().PgConn().PID())).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-first:
			t.Fatalf("erasure finished without waiting for the capture update: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-tick.C:
		}
	}
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}

	check := func(wantState string, wantMatches int) {
		t.Helper()
		var matches, kept int
		if err := db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE lower(btrim(email))=$1),
			count(*) FILTER (WHERE source_id=$2 AND id=$3 AND email=$4 AND version=2)
			FROM commerce.recovery_generations`, subject, source, changed, replacement).Scan(&matches, &kept); err != nil {
			t.Fatal(err)
		}
		if state := readErasure(t, db, id).State; state != wantState || matches != wantMatches || kept != 1 {
			t.Fatalf("after recovery window: state=%s matching=%d updated=%d; want %s/%d/1", state, matches, kept, wantState, wantMatches)
		}
	}
	check("accounts", 1) // 256 candidates, 255 deleted. The tail still needs a second window.
	if got, err := worker.step(ctx, store, id, token); err != nil || got != erasureAdvanced {
		t.Fatalf("second window: %v %v", got, err)
	}
	check("purging", 0)
}
