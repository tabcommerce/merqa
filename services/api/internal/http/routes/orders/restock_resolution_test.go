package orders

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
)

func TestResolveRefundRestockRequiresOrderAndStockPermissions(t *testing.T) {
	s := newSite(t)
	id, line := s.place(1)
	cmd := uuid.New()
	ctx := t.Context()
	if _, err := s.db.Exec(ctx, "INSERT INTO commerce.order_refunds(order_id,ledger_refund_id,amount,restocked) VALUES($1,$2,23.80,false)", id, cmd); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(ctx, "INSERT INTO commerce.stock_restock_pending(order_id,command_id,line_id,owner_id,location_id,quantity) VALUES($1,$2,$3,$4,12,1)", id, cmd, line, s.shirt); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/orders/%d/refund-restocks/resolve", id)
	body := fmt.Sprintf(`{"key":%q,"command_id":%q,"expected_version":%q,"decision":"post","reason":"Confirmed warehouse receipt"}`, uuid.NewString(), cmd.String(), s.version(id))
	for _, perm := range []string{"orders.write", "products.write"} {
		s.want(s.call(staff(s.store, perm), "POST", path, body), 403, "permission_required")
	}
	if s.count("SELECT count(*) FROM commerce.stock_restock_pending WHERE order_id=$1", id) != 1 {
		t.Fatal("unauthorized mutation")
	}
	s.want(s.call(staff(s.store, "orders.write", "products.write"), "POST", path, body), 200, "")
	if s.count("SELECT count(*) FROM commerce.stock_restock_pending WHERE order_id=$1", id) != 0 {
		t.Fatal("resolution not posted")
	}
}
