package auditretention

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/platform/pgtest"
)

// K-06: rows past retention go, rows written before audit summaries become summaries (legacy
// customer ids redacted, failure text cut), and rows already minimized stay as they are.
func TestRetentionDeletesExpiredAndScrubsLegacyRows(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := context.Background()
	pgtest.Store(t, db)
	now := time.Now()
	// Rows as an API before audit summaries wrote them: the column default was false then.
	legacy := `INSERT INTO audit_events(action,resource_type,resource_id,changes,outcome,error,created_at,minimized) VALUES ($1, $2, $3, $4, $5, $6, $7, false)`
	for _, row := range [][]any{
		{"product.update", "product", "7", `{"request":{"name":"Secret product","stock_quantity":3},"before":{"name":"Old"},"after":null}`, "failed", strings.Repeat("x", 400), now},
		{"customer.annotate", "customer", "YW5uQGV4YW1wbGUudGVzdA", `{"request":{"note":"VIP"}}`, "succeeded", nil, now},
		{"product.update", "product", "8", `{"request":{"name":"Expired"}}`, "succeeded", nil, now.Add(-400 * 24 * time.Hour)},
	} {
		if _, err := db.Exec(ctx, legacy, row...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, `INSERT INTO audit_events(action,resource_type,resource_id,changes,outcome) VALUES ('product.update', 'product', '9', '{"v":2,"request":{"name":"h:000000000000"}}', 'succeeded')`); err != nil {
		t.Fatal(err)
	}

	s := &Service{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }, Batch: 1}
	s.Run(ctx)

	rows, err := db.Query(ctx, `SELECT resource_id, changes::text, coalesce(error,''), minimized FROM audit_events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var id, changes, failure string
		var minimized bool
		if err := rows.Scan(&id, &changes, &failure, &minimized); err != nil {
			t.Fatal(err)
		}
		if !minimized || strings.Contains(changes, "Secret") || strings.Contains(changes, "VIP") || strings.Contains(changes, "Old") {
			t.Errorf("row %s not scrubbed: %s minimized=%t", id, changes, minimized)
		}
		if len([]rune(failure)) > 301 {
			t.Errorf("row %s keeps %d characters of failure text", id, len([]rune(failure)))
		}
		got = append(got, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "7,redacted,9" {
		t.Fatalf("rows left = %v, want the product, the redacted customer and the minimized row; the expired row deleted", got)
	}
	var kept string
	if err := db.QueryRow(ctx, `SELECT changes::text FROM audit_events WHERE resource_id='7'`).Scan(&kept); err != nil || !strings.Contains(kept, `"stock_quantity": 3`) || !strings.Contains(kept, `"name": "h:`) {
		t.Fatalf("summary = %s (%v), want counts kept and text digested", kept, err)
	}
}
