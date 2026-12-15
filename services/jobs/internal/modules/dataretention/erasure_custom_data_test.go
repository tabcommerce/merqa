package dataretention

import (
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/customdata"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

func TestCustomerMetafieldsErasureExactSourceAndQuota(t *testing.T) {
	ctx := t.Context()
	db := pgtest.FreshDB(t)
	logger := slog.New(slog.DiscardHandler)
	if err := riverqueue.Migrate(ctx, db, logger); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	store := pgtest.Store(t, db)
	source, otherSource := uuid.New(), uuid.New()
	const customer = int64(9007199254740993)
	const payload = `{"custom":{"note":"\u003cprivate\u003e & café\u2028"}}`
	// Go's JSON encoder escapes &, <, > and U+2028; jsonb's text format is not
	// the amount charged by the writer. Seed the charge for the compact form.
	const charged = int64(len(`{"custom":{"note":"\u003cprivate\u003e \u0026 café\u2028"}}`))
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.native_metafield_documents(source_id,id,owner_type,owner_id,values_json) VALUES ($1, 31, 'customer', $3, $4), ($2, 32, 'customer', $3, '{}'), ($1, 33, 'customer', 17, '{}'), ($1, 34, 'product', $3, '{}')`, source, otherSource, customer, payload)
	exec(`INSERT INTO commerce.custom_data_commands(operation,idempotency_key,request_digest,result_id,result_revision,result_json,expires_at) SELECT op, k, sha256(convert_to(k,'UTF8')), id, 1, $1, now()+ttl
		FROM (VALUES ('metafields.patch','subject',31,interval '1 day'),('metafields.patch','expired-subject',31,interval '-1 day'),
		('metafields.patch','other-source',32,interval '1 day'),('metafields.patch','other-customer',33,interval '1 day'),
		('metafields.patch','product',34,interval '1 day'),('entry.update','same-result-id',31,interval '1 day')) t(op,k,id,ttl)`, payload)
	exec(`INSERT INTO commerce.extension_usage(used_rows,used_bytes) VALUES (4, $1::bigint+6)`, charged)
	jobs := roletest.Committed(t, db, "../../../../../db/roles/jobs.sql", "custom_erasure_jobs_")
	worker := &Erasures{DB: jobs, CustomDataUsage: customdata.ApplyUsage, Logger: logger}
	request := func(email string, source any, customer any) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		err := db.QueryRow(ctx, `INSERT INTO commerce.privacy_erasures(requested_by,email,customer_source_id,customer_id,state) VALUES (gen_random_uuid(), $1, $2, $3, 'accounts') RETURNING id`, email, source, customer).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	assertFacts := func(wantDocs []int64, wantKeys []string, wantRows, wantBytes int64) {
		t.Helper()
		var docs []int64
		var keys []string
		var rows, bytes int64
		if err := db.QueryRow(ctx, `SELECT used_rows,used_bytes,
			ARRAY(SELECT id FROM commerce.native_metafield_documents ORDER BY id),
			ARRAY(SELECT idempotency_key FROM commerce.custom_data_commands WHERE result_id<>0 ORDER BY idempotency_key COLLATE "C")
			FROM commerce.extension_usage`).Scan(&rows, &bytes, &docs, &keys); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(docs, wantDocs) || !slices.Equal(keys, wantKeys) || rows != wantRows || bytes != wantBytes {
			t.Fatalf("customer metafields accounting: docs=%v receipts=%v quota=%d/%d, want %v %v %d/%d", docs, keys, rows, bytes, wantDocs, wantKeys, wantRows, wantBytes)
		}
	}
	allDocs := []int64{31, 32, 33, 34}
	keptKeys := []string{"other-customer", "other-source", "product", "same-result-id"}
	allKeys := append(append([]string{"expired-subject"}, keptKeys...), "subject")
	run := func() {
		t.Helper()
		if claimed, err := worker.RunOne(ctx); !claimed || err != nil {
			t.Fatalf("customer erasure claimed=%t: %v", claimed, err)
		}
	}
	request("subject@example.test", nil, nil)
	run()
	assertFacts(allDocs, allKeys, 4, charged+6)
	request("", source, customer)
	var expires time.Time
	if err := db.QueryRow(ctx, `SELECT expires_at FROM commerce.custom_data_commands WHERE idempotency_key='subject'`).Scan(&expires); err != nil {
		t.Fatal(err)
	}
	run()
	assertFacts([]int64{32, 33, 34}, keptKeys, 3, 6)
	var redacted bool
	if err := db.QueryRow(ctx, `SELECT result_id=0 AND result_revision=0 AND result_json IS NULL AND request_digest=decode(repeat('00',32),'hex') AND expires_at=$1
		AND NOT EXISTS(SELECT FROM commerce.custom_data_commands WHERE idempotency_key='expired-subject')
		FROM commerce.custom_data_commands WHERE operation='metafields.patch' AND idempotency_key='subject'`, expires).Scan(&redacted); err != nil || !redacted {
		t.Fatalf("erasure did not leave only a value-free denial marker with original expiry: %v", err)
	}
	request("", source, customer)
	run()
	assertFacts([]int64{32, 33, 34}, keptKeys, 3, 6)

	// A lock held by a writer must fence the delete. A subsequent insufficient
	// quota must roll back the document, receipt and progress in the same step.
	id := request("", otherSource, customer)
	lock, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	if _, err := lock.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('custom-data:' || $1::uuid::text,0))`, store); err != nil {
		t.Fatal(err)
	}
	roleCfg := jobs.Config()
	roleCfg.ConnConfig.RuntimeParams["lock_timeout"] = "100ms"
	blocked, err := pgxpool.NewWithConfig(ctx, roleCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer blocked.Close()
	var timeout *pgconn.PgError
	if claimed, err := (&Erasures{DB: blocked, Logger: logger}).RunOne(ctx); !claimed || !errors.As(err, &timeout) || timeout.Code != "55P03" {
		t.Fatalf("customer erasure did not wait for writer's graph lock: claimed=%t, %v", claimed, err)
	}
	if err := lock.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	assertFacts([]int64{32, 33, 34}, keptKeys, 3, 6)
	exec(`UPDATE commerce.extension_usage SET used_bytes=1`)
	exec(`UPDATE commerce.privacy_erasures SET retry_at=now() WHERE id=$1`, id)
	if claimed, err := worker.RunOne(ctx); !claimed || err == nil || !strings.Contains(err.Error(), "extension usage release exceeds allocation") {
		t.Fatalf("customer erasure ignored quota inconsistency: claimed=%t, %v", claimed, err)
	}
	assertFacts([]int64{32, 33, 34}, keptKeys, 3, 1)
	var state string
	if err := db.QueryRow(ctx, `SELECT state FROM commerce.privacy_erasures WHERE id=$1`, id).Scan(&state); err != nil || state != "accounts" {
		t.Fatalf("failed erasure advanced its state: %s, %v", state, err)
	}
	exec(`UPDATE commerce.extension_usage SET used_bytes=6`)
	exec(`UPDATE commerce.privacy_erasures SET retry_at=now() WHERE id=$1`, id)
	run()
	assertFacts([]int64{33, 34}, []string{"other-customer", "product", "same-result-id"}, 2, 4)
}

func TestOrderFieldsErasedWithCustomer(t *testing.T) {
	ctx := t.Context()
	db := pgtest.FreshDB(t)
	store := pgtest.Store(t, db)
	logger := slog.New(slog.DiscardHandler)
	if err := riverqueue.Migrate(ctx, db, logger); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,customer_id) VALUES(1,99),(2,99),(3,100);
 INSERT INTO commerce.native_metafield_documents(id,source_id,owner_type,owner_id,values_json)
 SELECT id,store_id,'order',id,'{"custom":{"note":"private"},"app_demo":{"note":"secret"}}' FROM store_identity,commerce.orders;
 INSERT INTO commerce.custom_data_commands(operation,idempotency_key,request_digest,result_id,result_revision,result_json,expires_at)
 SELECT 'metafields.patch','order'||id,sha256('digest'),id,1,values_json,now()+interval '1 day' FROM commerce.native_metafield_documents;
 INSERT INTO commerce.extension_usage(used_rows,used_bytes) SELECT count(*),sum(commerce.custom_values_bytes(values_json)) FROM commerce.native_metafield_documents`); err != nil {
		t.Fatal(err)
	}
	jobs := roletest.Committed(t, db, "../../../../../db/roles/jobs.sql", "order_erasure_jobs_")
	worker := &Erasures{DB: jobs, CustomDataUsage: customdata.ApplyUsage, Logger: logger}
	for i, source := range []uuid.UUID{uuid.New(), store} {
		if _, err := db.Exec(ctx, `INSERT INTO commerce.privacy_erasures(requested_by,email,customer_source_id,customer_id,state) VALUES(gen_random_uuid(),'',$1,99,'accounts')`, source); err != nil {
			t.Fatal(err)
		}
		if claimed, err := worker.RunOne(ctx); !claimed || err != nil {
			t.Fatal(claimed, err)
		}
		var ok bool
		if err := db.QueryRow(ctx, `SELECT used_rows=$1 AND used_bytes=(SELECT sum(commerce.custom_values_bytes(values_json)) FROM commerce.native_metafield_documents)
 AND (SELECT count(*) FROM commerce.custom_data_commands WHERE result_id<>0 OR result_json IS NOT NULL)=$1
 AND EXISTS(SELECT FROM commerce.native_metafield_documents WHERE owner_id=3)
 AND (SELECT count(*) FROM commerce.orders)=3 FROM commerce.extension_usage`, 3-2*i).Scan(&ok); err != nil || !ok {
			t.Fatal("erasure scope/usage", i, err)
		}
	}
}

func TestGuestOrderFieldsErasedByExactBillingEmail(t *testing.T) {
	ctx := t.Context()
	db := pgtest.FreshDB(t)
	pgtest.Store(t, db)
	logger := slog.New(slog.DiscardHandler)
	if err := riverqueue.Migrate(ctx, db, logger); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,customer_id,billing_address) VALUES
 (1,NULL,'{"email":" Guest@Example.com "}'),(2,NULL,'{"email":"otherguest@example.com"}'),
 (3,99,'{"email":"guest@example.com"}'),(4,NULL,'{}');
 INSERT INTO commerce.native_metafield_documents(id,source_id,owner_type,owner_id,values_json)
 SELECT id,store_id,'order',id,'{"custom":{"note":"private"},"app_demo":{"note":"secret"}}' FROM store_identity,commerce.orders;
 INSERT INTO commerce.custom_data_commands(operation,idempotency_key,request_digest,result_id,result_revision,result_json,expires_at)
 SELECT 'metafields.patch','guest'||id,sha256('digest'),id,1,values_json,now()+interval '1 day' FROM commerce.native_metafield_documents;
 INSERT INTO commerce.extension_usage(used_rows,used_bytes) SELECT count(*),sum(commerce.custom_values_bytes(values_json)) FROM commerce.native_metafield_documents;
 INSERT INTO commerce.privacy_erasures(requested_by,email,state) VALUES(gen_random_uuid(),'guest@example.com','accounts')`); err != nil {
		t.Fatal(err)
	}
	jobs := roletest.Committed(t, db, "../../../../../db/roles/jobs.sql", "guest_erasure_jobs_")
	worker := &Erasures{DB: jobs, CustomDataUsage: customdata.ApplyUsage, Logger: logger}
	if claimed, err := worker.RunOne(ctx); !claimed || err != nil {
		t.Fatal(claimed, err)
	}
	var ok bool
	if err := db.QueryRow(ctx, `SELECT used_rows=3 AND used_bytes=(SELECT sum(commerce.custom_values_bytes(values_json)) FROM commerce.native_metafield_documents)
 AND NOT EXISTS(SELECT FROM commerce.native_metafield_documents WHERE owner_id=1)
 AND (SELECT count(*) FROM commerce.native_metafield_documents)=3
 AND EXISTS(SELECT FROM commerce.custom_data_commands WHERE idempotency_key='guest1' AND result_id=0 AND result_json IS NULL)
 AND (SELECT count(*) FROM commerce.orders)=4 FROM commerce.extension_usage`).Scan(&ok); err != nil || !ok {
		t.Fatal("guest erasure scope/usage", err)
	}
}
