package storeexit

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	labels "tabcommerce.io/platform/shippinglabels"
)

func TestShippingLabelsRoundTrip(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	old, _ := sealedbox.GenerateKey()
	target, _ := sealedbox.GenerateKey()
	raw, _ := json.Marshal(labels.Credential{Provider: "shippo", Mode: "test", Key: "synthetic-private-key"})
	box, _ := old.Public().Seal(raw)
	if _, e := db.Exec(ctx, `INSERT INTO shipping_provider_connections VALUES('shippo',$1,$2,now(),'{"mode":"test"}')`, box, hex.EncodeToString(old.Public().KeyID())); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(ctx, `INSERT INTO commerce.orders(id) VALUES(10); INSERT INTO commerce.shipping_labels(id,order_id,provider,idempotency_key,attempt,status,carrier,service,receipt) VALUES(18,10,'shippo','intent',1,'purchased','USPS','Priority','{}')`); e != nil {
		t.Fatal(e)
	}
	var labelsOut, connections, again bytes.Buffer
	src := sqlc.New(db)
	dst := exitrestore.New(db)
	if n, e := writeShippingLabels(ctx, src, uuid.Nil, time.Time{}, &labelsOut); n != 1 || e != nil {
		t.Fatalf("labels %d %v", n, e)
	}
	if n, e := writeShippingConnections(ctx, src, uuid.Nil, time.Time{}, &connections); n != 1 || e != nil || bytes.Contains(connections.Bytes(), []byte("synthetic-private-key")) {
		t.Fatalf("connections %d %v", n, e)
	}
	if _, e := db.Exec(ctx, "DELETE FROM commerce.shipping_labels; DELETE FROM shipping_provider_connections"); e != nil {
		t.Fatal(e)
	}
	if e := restoreShippingLabels(ctx, dst, uuid.Nil, time.Time{}, bytes.NewReader(labelsOut.Bytes()), 1); e != nil {
		t.Fatal(e)
	}
	if _, e := writeShippingLabels(ctx, src, uuid.Nil, time.Time{}, &again); e != nil || !bytes.Equal(again.Bytes(), labelsOut.Bytes()) {
		t.Fatal("label facts changed", e)
	}
	if e := restoreShippingConnections(WithShippingReseal(ctx, old, target.Public()), dst, uuid.Nil, time.Time{}, &connections, 1); e != nil {
		t.Fatal(e)
	}
	c, e := src.GetLabelCredential(ctx, "shippo")
	if e != nil {
		t.Fatal(e)
	}
	restored, e := labels.OpenCredential(target, "shippo", c.SealedCredentials)
	if e != nil || restored.Key != "synthetic-private-key" || bytes.Equal(c.SealedCredentials, box) {
		t.Fatalf("reseal failed %v", e)
	}
}
