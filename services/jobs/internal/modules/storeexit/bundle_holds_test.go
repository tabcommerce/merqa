package storeexit

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
)

// A hold that expired while the archive was in transit still belongs to the
// snapshot. Its absolute expiry must remain unchanged after restoration.
func TestStockHoldSnapshotRoundTrip(t *testing.T) {
	ctx := t.Context()
	src, dst := pgtest.PristinePool(t), pgtest.PristinePool(t)
	store := pgtest.Store(t, src)
	cutoff := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	if _, err := src.Exec(ctx, `INSERT INTO commerce.stock_locations(location_id,rank,fulfills_online) VALUES(7,1,true);
	INSERT INTO commerce.stock_owners(owner_id) VALUES(820);
	INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(820,7,10);
	INSERT INTO commerce.orders(id,number,checkout_id,order_state) VALUES(813,'A','51000000-0000-4000-8000-000000000001','pending')`); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Exec(ctx, `INSERT INTO commerce.stock_holds(order_id,checkout_id,owner_id,location_id,quantity,created_at,expires_at)
	VALUES(813,'51000000-0000-4000-8000-000000000001',820,7,2,$1::timestamptz-interval '1 hour',$1::timestamptz+interval '1 day'),
	(NULL,NULL,820,NULL,1,$1-interval '1 hour',NULL),
	(NULL,NULL,820,7,3,$1-interval '1 hour',$1+interval '1 hour'),
	(NULL,NULL,820,7,4,$1-interval '1 hour',$1),
	(NULL,NULL,820,7,5,$1-interval '1 hour',$1-interval '1 minute')`, cutoff); err != nil {
		t.Fatal(err)
	}
	b, err := writeBundle(ctx, src, store, t.TempDir(), partBytes, cutoff, privateReviewDir(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	objects := filepath.Join(t.TempDir(), "objects")
	if err = RestoreBundle(ctx, dst, store, b, objects); err != nil {
		t.Fatal(err)
	}
	const facts = `SELECT jsonb_agg(to_jsonb(h) ORDER BY h.id)::text,commerce.online_stock(820),count(*)
	  FROM commerce.stock_holds h WHERE expires_at IS NULL OR expires_at>$1`
	var before, after string
	var stock, count int
	if err = src.QueryRow(ctx, facts, cutoff).Scan(&before, &stock, &count); err != nil || stock != 7 || count != 3 {
		t.Fatal("source", err, stock, count)
	}
	if err = dst.QueryRow(ctx, facts, cutoff).Scan(&after, &stock, &count); err != nil || stock != 7 || count != 3 || before != after {
		t.Fatal("restored reservations", err, stock, count)
	}
	if err = dst.QueryRow(ctx, `SELECT count(*) FROM commerce.stock_holds`).Scan(&count); err != nil || count != 3 {
		t.Fatal("expired rows restored", err, count)
	}
	if _, err = ReexportRestoredBundle(ctx, dst, store, t.TempDir(), b, objects); err != nil {
		t.Fatal(err)
	}
}

func TestRejectInvalidStockHold(t *testing.T) {
	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	id := uuid.NewString()
	fact := map[string]any{"id": id, "owner_id": 1, "location_id": nil, "quantity": 1, "order_id": nil, "checkout_id": nil, "created_at": cutoff, "expires_at": nil}
	check := func() error {
		var b bytes.Buffer
		raw, _ := json.Marshal(fact)
		key, _ := json.Marshal([]string{id})
		b.WriteString("[\n")
		if err := json.NewEncoder(&b).Encode(commerceRow{"stock_holds", key, raw}); err != nil {
			t.Fatal(err)
		}
		b.WriteString("]\n")
		return restoreNativeCommerce(t.Context(), nil, uuid.Nil, cutoff, checkOnly{&b}, 1)
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	for field, bad := range map[string]any{"id": uuid.NewString(), "quantity": 0, "owner_id": nil, "expires_at": cutoff, "secret": "unexpected"} {
		old, exists := fact[field]
		fact[field] = bad
		if err := check(); err == nil {
			t.Fatal("accepted invalid reservation", field)
		}
		if exists {
			fact[field] = old
		} else {
			delete(fact, field)
		}
	}
}
