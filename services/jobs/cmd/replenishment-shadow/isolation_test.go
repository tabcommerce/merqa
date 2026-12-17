package main

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"sync/atomic"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

type rejectShadowRequests struct{ calls atomic.Int32 }

func (r *rejectShadowRequests) RoundTrip(*http.Request) (*http.Response, error) {
	r.calls.Add(1)
	return nil, errors.New("unexpected network request from offline replay")
}

func TestShadowLeavesStoreAndDeliveryChannelsUntouched(t *testing.T) {
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	t.Setenv("POSTGRES_DSN", db.Config().ConnString())
	old := http.DefaultTransport
	guard := new(rejectShadowRequests)
	http.DefaultTransport = guard
	t.Cleanup(func() { http.DefaultTransport = old })

	if _, err := db.Exec(t.Context(), `
UPDATE commerce.purchase_settings SET enrolling=true,notices=true,charging=true;
INSERT INTO commerce.products(id,title,slug,status,product_kind,regular_price,manage_stock,sku)
 VALUES(701,'Food','food','active','simple',39.99,true,'food');
INSERT INTO commerce.stock_locations(location_id,rank) VALUES(1,1);
INSERT INTO commerce.stock_owners(owner_id) VALUES(701);
INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(701,1,10);`); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		t.Helper()
		var state string
		if err := db.QueryRow(t.Context(), `
SELECT jsonb_build_array(
 (SELECT jsonb_agg(b ORDER BY owner_id, location_id) FROM commerce.stock_balances b),
 (SELECT count(*) FROM commerce.stock_holds),
 (SELECT count(*) FROM commerce.stock_movements),
 (SELECT count(*) FROM commerce.orders),
 (SELECT count(*) FROM commerce.purchase_contracts),
 (SELECT count(*) FROM commerce.purchase_cycles),
 (SELECT count(*) FROM commerce.purchase_attempts),
 (SELECT count(*) FROM commerce.purchase_events),
 (SELECT count(*) FROM commerce.payment_outbox),
 (SELECT count(*) FROM commerce.payment_captures),
 (SELECT count(*) FROM public.notification_deliveries)
)::text`).Scan(&state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	before := snapshot()
	for _, path := range []string{"testdata/two-cycles.json", "testdata/reminder.json"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var first bytes.Buffer
		for i := range 2 {
			var out bytes.Buffer
			if err := run(bytes.NewReader(data), &out); err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				first = out
			} else if !bytes.Equal(out.Bytes(), first.Bytes()) {
				t.Fatalf("non-deterministic replay of %s", path)
			}
			if snapshot() != before || guard.calls.Load() != 0 {
				t.Fatalf("side effects after %s iteration %d", path, i+1)
			}
		}
	}
}
