package discountcodes

import (
	"context"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func batchFixture(t *testing.T, total int) (*Worker, int64, int64) {
	t.Helper()
	db := pgtest.Pool(t)
	ctx := context.Background()
	var rule, id int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.discounts(title,method,status,starts_at,definition) VALUES('Batch','code','active',now(),'{"version":1}') RETURNING id`).Scan(&rule); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO commerce.discount_code_batches(discount_id,total,prefix,length) VALUES($1,$2,'A-',12) RETURNING id`, rule, total).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return New(db), rule, id
}
func TestHundredThousandCodeBatchResumesFromCheckpoint(t *testing.T) {
	w, _, id := batchFixture(t, 100000)
	ctx := context.Background()
	for range 37 {
		done, err := w.chunk(ctx, id)
		if err != nil || done {
			t.Fatalf("early stop %v %v", done, err)
		}
	}
	var generated int
	if err := w.db.QueryRow(ctx, `SELECT generated FROM commerce.discount_code_batches WHERE id=$1`, id).Scan(&generated); err != nil || generated != 37000 {
		t.Fatalf("checkpoint %d %v", generated, err)
	}
	restarted := New(w.db)
	if err := restarted.run(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := restarted.run(ctx, id); err != nil {
		t.Fatal(err)
	}
	var count, unique int
	var status string
	if err := w.db.QueryRow(ctx, `SELECT count(c.id),count(DISTINCT normalized_code),b.status FROM commerce.discount_code_batches b JOIN commerce.discount_codes c ON c.batch_id=b.id WHERE b.id=$1 GROUP BY b.status`, id).Scan(&count, &unique, &status); err != nil || count != 100000 || unique != count || status != "completed" {
		t.Fatalf("codes %d/%d %s %v", unique, count, status, err)
	}
}
func TestBatchFailsTerminallyWhenRuleArchived(t *testing.T) {
	w, rule, id := batchFixture(t, 100)
	ctx := context.Background()
	if _, err := w.db.Exec(ctx, `UPDATE commerce.discounts SET status='archived' WHERE id=$1`, rule); err != nil {
		t.Fatal(err)
	}
	if err := w.run(ctx, id); err != nil {
		t.Fatal(err)
	}
	var reason string
	if err := w.db.QueryRow(ctx, `SELECT failure FROM commerce.discount_code_batches WHERE id=$1 AND status='failed' AND generated=0`, id).Scan(&reason); err != nil || reason == "" {
		t.Fatalf("failed status: %q %v", reason, err)
	}
}
