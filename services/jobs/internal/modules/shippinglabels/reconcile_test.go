package shippinglabels

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/riverqueue/river"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	labels "tabcommerce.io/platform/shippinglabels"
)

type lookup struct {
	labels.Provider
	keys []string
}

func (f *lookup) Recover(_ context.Context, _ string, r *labels.Receipt) (bool, error) {
	f.keys = append(f.keys, r.RequestID)
	if r.RequestID == "lost" {
		return false, nil
	}
	r.TransactionID = "tx"
	r.State = "purchased"
	return true, nil
}

func TestRequestedLabelsConvergeAfterCrash(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	ring, _ := sealedbox.GenerateKey()
	w := New(db, ring)
	fake := &lookup{}
	w.providers["shippo"] = fake
	raw, _ := json.Marshal(labels.Credential{Provider: "shippo", Mode: "test", Key: "key"})
	box, _ := ring.Public().Seal(raw)
	if _, e := db.Exec(ctx, `INSERT INTO shipping_provider_connections(provider,sealed_credentials,sealing_key_id,verified_at) VALUES('shippo',$1,'k',now())`, box); e != nil {
		t.Fatal(e)
	}
	for i, k := range []string{"found", "lost"} {
		order := int64(10 + i)
		if _, e := db.Exec(ctx, "INSERT INTO commerce.orders(id) VALUES($1)", order); e != nil {
			t.Fatal(e)
		}
		raw, _ = json.Marshal(labels.Receipt{RequestID: k, OrderID: order})
		var id int64
		if e := db.QueryRow(ctx, `INSERT INTO commerce.shipping_labels(order_id,provider,idempotency_key,attempt,status,carrier,service,receipt,updated_at) VALUES ($1,'shippo',$2,1,'requested','','',$3,now()-interval '1 hour') RETURNING id`, order, k, raw).Scan(&id); e != nil {
			t.Fatal(e)
		}
		job := &river.Job[labels.ReconcileArgs]{Args: labels.ReconcileArgs{LabelID: id}}
		for range 2 {
			if e := w.Work(ctx, job); e != nil {
				t.Fatal(e)
			}
		}
		row, e := w.q.GetShippingLabel(ctx, id)
		want := []string{"purchased", "failed"}[i]
		if e != nil || row.Status != want {
			t.Fatalf("state %s expected %s: %v", row.Status, want, e)
		}
	}
	if len(fake.keys) != 2 || fake.keys[0] != "found" || fake.keys[1] != "lost" {
		t.Fatalf("lookup keys %v", fake.keys)
	}
}
