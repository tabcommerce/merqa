package stages

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestCustomerImportUpdatesBothAddresses(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	sample := json.RawMessage(`{"email":"buyer@example.test","registered_at":"2020-02-01 09:00:00","first_name":"Sam","accepts_marketing":true,"billing":{"city":"Bonn","phone":"123"},"shipping":{"city":"Berlin"}}`)
	id, err := WriteCustomer(ctx, tx, 0, sample, nil)
	if err != nil {
		t.Fatal(err)
	}
	sample = json.RawMessage(`{"email":"updated@example.test","registered_at":"2020-02-01 09:00:00","billing":{"city":"Paris","phone":"456"},"shipping":{"city":"Lyon"}}`)
	next, err := WriteCustomer(ctx, tx, id, sample, nil)
	if err != nil || next != id {
		t.Fatal(next, err)
	}
	var matched, count int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM commerce.customers c JOIN commerce.customer_addresses b ON c.default_billing_address_id=b.id JOIN commerce.customer_addresses s ON c.default_shipping_address_id=s.id WHERE c.id=$1 AND c.email='updated@example.test' AND NOT c.accepts_marketing AND b.city='Paris' AND b.phone='456' AND s.city='Lyon'`, id).Scan(&matched)
	if err != nil || matched != 1 {
		t.Fatal(matched, err)
	}
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM commerce.customer_addresses WHERE customer_id=$1`, id).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}
