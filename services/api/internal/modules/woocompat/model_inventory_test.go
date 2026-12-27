package woocompat_test

import (
	"encoding/json"
	"testing"
)

func TestERPSharedStockAndRemainingFulfillment(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	_, e := f.db.Exec(ctx, `UPDATE commerce.products SET manage_stock=true WHERE id=811;
 INSERT INTO commerce.product_variants(id,product_id,status,regular_price) VALUES (813,811,'publish',10);
 INSERT INTO commerce.stock_locations(location_id,rank,fulfills_online) VALUES(7,1,true);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(811);
 INSERT INTO commerce.stock_balances VALUES(811,7,5),(811,0,0);
 INSERT INTO commerce.stock_holds(owner_id,location_id,quantity,expires_at) VALUES(811,7,2,now()+interval '1 hour');
 UPDATE commerce.order_lines SET quantity=3 WHERE id=1;
 WITH f AS (INSERT INTO commerce.order_fulfillments(order_id,status) VALUES(710,'fulfilled'),(710,'reversed') RETURNING id)
 INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity) SELECT 710,id,1,1,1 FROM f`)
	if e != nil {
		t.Fatal(e)
	}
	for range 2 {
		for _, op := range [][2]string{{"products/811/variations/812", `{"stock_quantity":4}`}, {"orders/710", `{"status":"completed"}`}} {
			if w := f.call("PUT", op[0], op[1]); w.Code != 200 {
				t.Fatal(op[0], w.Code, w.Body.String())
			}
		}
	}
	if w := f.call("POST", "orders/710/shipment-trackings", `{"tracking_provider":"DHL","tracking_number":"ambiguous"}`); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	w := f.call("GET", "products/811/variations", "")
	var rows []struct {
		Quantity int `json:"stock_quantity"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 2 || rows[0].Quantity != 4 || rows[1].Quantity != 4 {
		t.Fatal(w.Body.String(), e)
	}
	var ok bool
	if e = f.db.QueryRow(ctx, `SELECT commerce.online_stock(811)=2 AND (SELECT quantity=-1 FROM commerce.stock_balances WHERE owner_id=811 AND location_id=0)
 AND (SELECT count(*)=1 FROM commerce.stock_movements WHERE owner_id=811)
 AND (SELECT count(*)=2 AND sum(l.quantity)=3 FROM commerce.order_fulfillment_lines l JOIN commerce.order_fulfillments f ON f.id=l.fulfillment_id WHERE f.order_id=710 AND f.status='fulfilled')
 AND (SELECT count(*)=1 FROM commerce.order_fulfillments WHERE order_id=710 AND status='reversed' AND tracking_number IS NULL)
 AND NOT EXISTS(SELECT FROM commerce.order_fulfillments WHERE tracking_number='ambiguous')`).Scan(&ok); e != nil || !ok {
		t.Fatal("ERP stock or shipment mismatch", e)
	}
}

func TestERPReceiptCannotFollowRecreatedSharedVariation(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	if _, err := f.db.Exec(ctx, `UPDATE commerce.products SET manage_stock=true WHERE id=811;
 INSERT INTO commerce.stock_owners(owner_id) VALUES(811);
 INSERT INTO commerce.stock_balances VALUES(811,0,5)`); err != nil {
		t.Fatal(err)
	}
	write := func(want int) {
		t.Helper()
		if w := f.call("PUT", "products/811/variations/812", `{"stock_quantity":4}`); w.Code != want {
			t.Fatalf("got %d, want %d: %s", w.Code, want, w.Body.String())
		}
	}
	write(200)
	write(200)
	if _, err := f.db.Exec(ctx, `DELETE FROM commerce.product_variants WHERE id=812;
 INSERT INTO commerce.product_variants(id,product_id,status,regular_price) VALUES(812,811,'publish',9)`); err != nil {
		t.Fatal(err)
	}
	write(409)
	var n int
	if err := f.db.QueryRow(ctx, "SELECT count(*) FROM commerce.stock_movements WHERE owner_id=811").Scan(&n); err != nil || n != 1 {
		t.Fatal("ERP replay affected replacement variant", n, err)
	}
}
