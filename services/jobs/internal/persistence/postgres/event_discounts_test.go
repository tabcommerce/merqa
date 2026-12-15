package postgres_test

import (
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestOrderPaidCarriesAllocationSummary(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	var order int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.orders DEFAULT VALUES RETURNING id`).Scan(&order); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `WITH rules AS (
 INSERT INTO commerce.discounts(title,method,status,starts_at,definition)
 SELECT 'Campaign','automatic','active',now(),'{"version":1}'::jsonb FROM generate_series(1,500) RETURNING id
), lines AS (
 INSERT INTO commerce.order_lines(order_id,quantity) SELECT $1,1 FROM generate_series(1,500) RETURNING id
)
INSERT INTO commerce.order_discount_allocations(discount_id,order_line_id,amount_minor)
SELECT r.id,l.id,17 FROM (SELECT id,row_number() OVER(ORDER BY id) AS n FROM rules) r
JOIN (SELECT id,row_number() OVER(ORDER BY id) AS n FROM lines) l ON l.n=r.n OR l.n=1+(r.n % 500)
`, order); err != nil {
		t.Fatal(err)
	}
	owner, hook := uuid.New(), uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,'owner@example.test','Owner','x')`, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO application_installations(id,creator_id,name,topics,desired_state,revision,config,created_at,updated_at) VALUES($1,$2,'test','{order.paid}','active',1,'x',now(),now())`, hook, owner); err != nil {
		t.Fatal(err)
	}
	appHook := uuid.New()
	if _, err := db.Exec(ctx, `WITH parent AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256('demo'),'{orders.read}',now(),now()+interval '1 hour',now()) RETURNING id),
 app AS (INSERT INTO external_apps(client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'{orders.read}',id,sha256('family'),sha256('refresh') FROM parent RETURNING token_id)
 INSERT INTO application_installations(id,creator_id,token_id,name,topics,desired_state,revision,config,created_at,updated_at)
 SELECT $1,$2,token_id,'demo','{order.paid}','active',1,'x',now(),now() FROM app`, appHook, owner); err != nil {
		t.Fatal(err)
	}
	now := pgtype.Timestamptz{Time: time.Now(), Valid: true}
	for _, topic := range []string{"order.paid", "discount.changed"} {
		original := fmt.Sprintf(`{"type":%q,"resource":{"id":%d}}`, topic, order)
		params := sqlc.QueueApplicationEventsParams{Applications: []uuid.UUID{hook, appHook}, Revisions: []int64{1, 1}, EventID: uuid.New(), Now: now, DeadlineAt: now, Topic: topic, Body: original}
		if err := sqlc.New(db).QueueApplicationEvents(ctx, params); err != nil {
			t.Fatal(err)
		}
		var body string
		if err := db.QueryRow(ctx, `SELECT body FROM app_event_deliveries WHERE event_id=$1 AND application_id=$2`, params.EventID, appHook).Scan(&body); err != nil || body != original {
			t.Fatalf("expected identity-only app event, err=%v", err)
		}
		if err := db.QueryRow(ctx, `SELECT body FROM app_event_deliveries WHERE event_id=$1 AND application_id=$2`, params.EventID, hook).Scan(&body); err != nil {
			t.Fatal(err)
		}
		if topic == "discount.changed" {
			if body != original {
				t.Fatal("summary on discount event")
			}
			continue
		}
		var out struct {
			Summary []struct {
				Amount int64 `json:"amount_minor"`
				Lines  int   `json:"line_count"`
			} `json:"discount_allocations"`
			Truncated bool   `json:"allocations_truncated"`
			Path      string `json:"allocations_path"`
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		if len(body) > 16384 || !out.Truncated || len(out.Summary) == 0 || len(out.Summary) >= 500 || out.Path != fmt.Sprintf("/api/public/v1/orders/%d/discount-allocations", order) {
			t.Fatalf("invalid bounded envelope: %d bytes, %d rules, %q", len(body), len(out.Summary), out.Path)
		}
		for _, entry := range out.Summary {
			if entry.Amount != 34 || entry.Lines != 2 {
				t.Fatalf("incorrect summary %+v", entry)
			}
		}
	}
}

func TestArchivedDiscountCodeSurvivesExportRestore(t *testing.T) {
	ctx := t.Context()
	source, target := pgtest.PristinePool(t), pgtest.PristinePool(t)
	_, err := source.Exec(ctx, `INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES(10,'Batch','code','active',now(),'{"version":1,"action":{"kind":"free_shipping"}}');
 INSERT INTO commerce.discount_code_batches(id,discount_id,total,prefix,length) VALUES(7,10,1,'',8);
 INSERT INTO commerce.discount_codes(id,discount_id,code,batch_id,archived_at) VALUES(21,10,'Welcome!',7,now());`)
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range []string{"discounts", "discount_codes"} {
		rows, err := sqlc.New(source).ExitDiscountsPage(ctx, sqlc.ExitDiscountsPageParams{Section: section})
		if err != nil || len(rows) != 1 {
			t.Fatalf("export %s: %v", section, err)
		}
		raw, err := json.Marshal([]map[string]any{{"section": section, "fact": json.RawMessage(rows[0].Fact)}})
		if err != nil {
			t.Fatal(err)
		}
		n, err := exitrestore.New(target).RestoreExitDiscounts(ctx, raw)
		if err != nil || n != 1 {
			t.Fatalf("restore %s: %v", section, err)
		}
	}
	var archived bool
	if err := target.QueryRow(ctx, `SELECT archived_at IS NOT NULL AND normalized_code IS NULL AND batch_id IS NULL AND code='Welcome!' FROM commerce.discount_codes WHERE id=21`).Scan(&archived); err != nil || !archived {
		t.Fatalf("restored archive: %v %v", archived, err)
	}
}
