package storeexit

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestOrderAnnotationsRoundTrip(t *testing.T) {
	src, dst := pgtest.PristinePool(t), pgtest.PristinePool(t)
	id := pgtest.Store(t, src)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", key.Encode())
	t.Setenv("PAYMENTS_SEALING_KEY", "")
	metadata, err := ExportEnvironment("order-round-trip", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithExportMetadata(WithInstance(t.Context()), metadata)
	if _, err = src.Exec(ctx, `INSERT INTO commerce.customers(id,email,tags) VALUES(91,'buyer@example.test','["buyer"]');
 INSERT INTO commerce.catalog_settings DEFAULT VALUES;
 INSERT INTO commerce.catalogs(catalog_id,currency,currency_decimals,position,properties) VALUES('trade','EUR',2,1,'{"name":"Trade"}'),('retail','EUR',2,2,'{"name":"Retail"}');
 UPDATE commerce.catalogs SET created_at='2024-01-01T12:00:00.123456Z' WHERE catalog_id='retail';
 INSERT INTO commerce.company_records(id,name,external_id,main_contact_id,note) VALUES(81,'Co','ACME',91,'Wholesale');
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES(82,81,'Branch','{"buyers":{"91":true},"catalog":"trade","catalog_ids":["trade","retail"]}');
 UPDATE commerce.company_records SET tax_id='TX',billing_address='{"city":"Berlin"}' WHERE id=82;
 INSERT INTO commerce.orders(id,number,order_state,currency,total_amount,archived,tags,guest_checkout,customer_id,business_purchase) VALUES
 (813,'A','processing','EUR',123.45,true,ARRAY['priority','配送'],false,91,'{"location_id":"82","company":"Original","location":"Branch","po":"PO-1","revision":"1"}'),
 (814,'B','completed','JPY',50,false,'{}',true,NULL,'{}'),
 (815,'C','completed','USD',5,false,'{}',false,91,'{}');
 -- A removed customer must not turn a past account order into a guest checkout.
 UPDATE commerce.orders SET customer_id=NULL WHERE id=815;
 INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,intent_digest,status,response)
 VALUES(813,'51000000-0000-4000-8000-000000000001','order.operation',sha256('order'),'completed','{"action":"return-receive"}');
 INSERT INTO commerce.stock_owners(owner_id) VALUES(820);
 INSERT INTO commerce.inventory_operation_receipts(request_id,action,target_id,status,intent_digest) VALUES
 ('51000000-0000-4000-8000-000000000002','stock.set_total',820,'applied',sha256('inventory')),
 ('51000000-0000-4000-8000-000000000003','stock.set_total',820,'prepared',NULL);
 UPDATE commerce.inventory_operation_receipts SET inventory_id=(SELECT inventory_id FROM commerce.stock_owners WHERE owner_id=820);
 DELETE FROM commerce.stock_owners WHERE owner_id=820;
 INSERT INTO commerce.stock_owners(owner_id) VALUES(820);
 ALTER SEQUENCE commerce.customers_id_seq RESTART WITH 100;
 ALTER SEQUENCE commerce.company_records_id_seq RESTART WITH 100;
 ALTER SEQUENCE commerce.orders_id_seq RESTART WITH 920;`); err != nil {
		t.Fatal(err)
	}
	if _, err = src.Exec(ctx, `INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json)
 VALUES($1,'order',813,'{"merchant":{"po":"PO-1"}}')`, id); err != nil {
		t.Fatal(err)
	}
	bundle, err := WriteBundle(ctx, src, id, t.TempDir(), privateReviewDir(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	objects := filepath.Join(t.TempDir(), "objects")
	if err := RestoreBundle(WithRestoreKeys(ctx, key, key.Public()), dst, id, bundle, objects); err != nil {
		t.Fatal(err)
	}
	const facts = `SELECT jsonb_agg(to_jsonb(o) ORDER BY o.id)::text FROM commerce.orders o`
	var before, after string
	if err = src.QueryRow(ctx, facts).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err = dst.QueryRow(ctx, facts).Scan(&after); err != nil || before != after {
		t.Fatalf("restored orders differ from the source snapshot: %v", err)
	}
	var ok bool
	if err = dst.QueryRow(ctx, `SELECT o.archived AND o.tags=ARRAY['priority','配送'] AND NOT o.guest_checkout
 AND o.business_purchase->>'company'='Original' AND c.purchasing->'buyers' ? u.id::text AND c.purchasing_catalog='trade'
 AND (SELECT count(*)=2 FROM commerce.company_catalog_assignments WHERE location_id=c.id)
 AND EXISTS (SELECT FROM commerce.catalogs WHERE catalog_id='retail' AND created_at='2024-01-01T12:00:00.123456Z')
 AND c.tax_id='TX' AND c.billing_address->>'city'='Berlin'
 AND EXISTS (SELECT FROM commerce.company_records p WHERE p.id=c.parent_id AND p.external_id='ACME' AND p.main_contact_id=u.id AND p.note='Wholesale')
 AND d.values_json->'merchant'->>'po'='PO-1'
 AND EXISTS (SELECT FROM commerce.order_operation_receipts r WHERE r.order_id=o.id
   AND r.intent_key='51000000-0000-4000-8000-000000000001' AND r.intent_digest=sha256('order')
   AND r.response->>'action'='return-receive')
 AND (SELECT count(*)=1 AND bool_and(status='applied' AND intent_digest=sha256('inventory')
   AND request_id='51000000-0000-4000-8000-000000000002') FROM commerce.inventory_operation_receipts)
 AND EXISTS (SELECT FROM commerce.inventory_operation_receipts r JOIN commerce.stock_identities i ON i.inventory_id=r.inventory_id
   JOIN commerce.stock_owners s ON s.owner_id=r.target_id WHERE i.retired_at IS NOT NULL AND s.inventory_id<>r.inventory_id)
 FROM commerce.orders o JOIN commerce.customers u ON u.id=o.customer_id
 JOIN commerce.company_records c ON c.id=(o.business_purchase->>'location_id')::bigint
 JOIN commerce.native_metafield_documents d ON d.owner_id=o.id AND d.owner_type='order' WHERE o.id=813`).Scan(&ok); err != nil || !ok {
		t.Fatalf("restored order lost its buyer, company or custom fields: %v", err)
	}
	if _, err = ReexportRestoredBundle(ctx, dst, id, t.TempDir(), bundle, objects); err != nil {
		t.Fatal(err)
	}
	var next int64
	if err = dst.QueryRow(ctx, `INSERT INTO commerce.orders(order_state) VALUES('processing') RETURNING id,guest_checkout`).Scan(&next, &ok); err != nil || next != 920 || !ok {
		t.Fatalf("order sequence or profile trigger was not restored: id=%d guest=%v err=%v", next, ok, err)
	}
}

func TestRejectIncompleteOrderFacts(t *testing.T) {
	check := func(facts map[string]any) error {
		t.Helper()
		raw, err := json.Marshal(facts)
		if err != nil {
			t.Fatal(err)
		}
		var wire bytes.Buffer
		wire.WriteString("[\n")
		if err = json.NewEncoder(&wire).Encode(commerceRow{"orders", json.RawMessage("[813]"), raw}); err != nil {
			t.Fatal(err)
		}
		wire.WriteString("]\n")
		return restoreNativeCommerce(t.Context(), nil, uuid.Nil, time.Time{}, checkOnly{&wire}, 1)
	}
	facts := map[string]any{"id": 813, "archived": false, "tags": []string{}, "business_purchase": map[string]any{}, "guest_checkout": false}
	if err := check(facts); err != nil {
		t.Fatal(err)
	}
	for key, bad := range map[string]any{"archived": "true", "tags": []int{1}, "business_purchase": []string{}, "guest_checkout": 1, "id": 814} {
		original := facts[key]
		delete(facts, key)
		if !errors.Is(check(facts), ErrInvalidBundle) {
			t.Errorf("accepted missing %s", key)
		}
		for _, val := range []any{nil, bad} {
			facts[key] = val
			if !errors.Is(check(facts), ErrInvalidBundle) {
				t.Errorf("accepted invalid %s (%v)", key, val)
			}
		}
		facts[key] = original
	}
}
