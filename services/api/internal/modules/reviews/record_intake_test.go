package reviews

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestRecordImportDryRunStableKeysAndScopedProducts(t *testing.T) {
	db := pgtest.Pool(t)
	s, ctx := RecordStore{db}, t.Context()
	scope := RecordScope{pgtest.Store(t, db), uuid.New()}
	product := ImportProduct{SKU: "green-S"}
	resolve := func(_ context.Context, sc RecordScope, refs []ImportProduct) (map[ImportProduct]int64, error) {
		if sc != scope {
			return nil, nil
		}
		return map[ImportProduct]int64{product: 17}, nil
	}
	row := ImportRow{Line: 9, Key: strings.Repeat("a", 64), Product: product, Author: "Ann Li", Email: "ann@example.org", Rating: 4, Body: "Green shirt", Title: "Good", Date: "2024-01-02", Reply: "Thanks", Photos: []string{"https://example.org/green.png"}, Verified: true}
	missing := row
	missing.Product = ImportProduct{ID: 123}
	missing.Key = strings.Repeat("b", 64)
	request := ImportRequest{DryRun: true, Rows: []ImportRow{row, missing, row}}
	r, err := s.Import(ctx, scope, request, resolve, nil)
	if err != nil || len(r) != 3 || r[0].Outcome != "ready" || r[1].Outcome != "invalid" || r[1].Field != "product" {
		t.Fatalf("preview: %+v %v", r, err)
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.review_records WHERE true`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("dry run wrote %d: %v", n, err)
	}
	request.DryRun = false
	r, err = s.Import(ctx, scope, request, resolve, nil)
	if err != nil || len(r) != 3 || r[0].Line != 9 || r[0].Outcome != "created" || len(r[0].Warnings) == 0 || r[2].Outcome != "exists" || r[0].ReviewID < 1 || r[0].ReviewID != r[2].ReviewID {
		t.Fatalf("apply: %+v %v", r, err)
	}
	id := r[0].ReviewID
	list, err := s.List(ctx, scope, Filter{ReviewID: id})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("read back: %+v %v", list, err)
	}
	got := list.Items[0]
	if got.ProductID != 17 || got.Status != "approved" || got.Rating != 4 || !got.Verified || got.Title != "Good" || got.Text != "Green shirt" || got.Reviewer != "Ann Li" || !strings.HasPrefix(got.CreatedAt, "2024-01-02") || len(got.Replies) != 1 || got.Replies[0].Text != "Thanks" {
		t.Fatalf("lost imported fields: %+v", got)
	}
	request.Rows = []ImportRow{row}
	request.Status = "hold"
	r, err = s.Import(ctx, scope, request, resolve, nil)
	if err != nil || r[0].Outcome != "exists" || r[0].ReviewID != id {
		t.Fatalf("retry: %+v %v", r, err)
	}
	r, err = s.Import(ctx, RecordScope{scope.Store, uuid.New()}, request, resolve, nil)
	if err != nil || r[0].Outcome != "invalid" || r[0].ReviewID != 0 {
		t.Fatalf("foreign lookup: %+v %v", r, err)
	}
}

func TestConcurrentFileImportReturnsOneCreatedAndSameScopedID(t *testing.T) {
	db, ctx := pgtest.Pool(t), t.Context()
	s := RecordStore{db}
	scope := RecordScope{pgtest.Store(t, db), uuid.New()}
	row := ImportRow{Key: strings.Repeat("0", 64), Product: ImportProduct{Handle: "shirt"}, Rating: 1, Body: "Missing button", Author: "Ann", Date: "2024-01-02"}
	req := ImportRequest{Status: "hold", Rows: []ImportRow{row}}
	const workers = 6
	results := make([][]ImportResult, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	var ready sync.WaitGroup
	ready.Add(workers)
	resolve := func(_ context.Context, _ RecordScope, _ []ImportProduct) (map[ImportProduct]int64, error) {
		ready.Done()
		ready.Wait()
		return map[ImportProduct]int64{row.Product: 21}, nil
	}
	for i := range workers {
		wg.Go(func() { results[i], errs[i] = s.Import(ctx, scope, req, resolve, nil) })
	}
	wg.Wait()
	created := 0
	for i, r := range results {
		if errs[i] != nil || len(r) != 1 || r[0].ReviewID < 1 || r[0].ReviewID != results[0][0].ReviewID {
			t.Fatalf("worker %d: %+v, %v", i, r, errs[i])
		}
		switch r[0].Outcome {
		case "created":
			created++
		case "exists":
		default:
			t.Fatalf("unexpected outcome: %+v", r)
		}
	}
	if created != 1 {
		t.Fatalf("%d rows created", created)
	}
	if got, err := s.List(ctx, scope, Filter{Status: "unapproved"}); err != nil || got.Total != 1 {
		t.Fatalf("held page: %+v %v", got, err)
	}
	peerDB := pgtest.IsolatedPool(t)
	peer := pgtest.Store(t, peerDB)
	for _, sc := range []RecordScope{{scope.Store, uuid.New()}, {peer, scope.Source}} {
		records := s
		if sc.Store == peer {
			records = RecordStore{peerDB}
		}
		ready.Add(1)
		r, err := records.Import(ctx, sc, req, resolve, nil)
		if err != nil || len(r) != 1 || r[0].Outcome != "created" || r[0].ReviewID <= 0 || (sc.Store == scope.Store && r[0].ReviewID == results[0][0].ReviewID) {
			t.Fatalf("foreign stable key collided: %+v %v", r, err)
		}
	}
}
