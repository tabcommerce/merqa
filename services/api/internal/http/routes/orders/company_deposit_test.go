package orders

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
)

func TestCompanyDepositRoute(t *testing.T) {
	s := newSite(t)
	id, _ := s.place(1)
	if _, err := s.db.Exec(t.Context(), `UPDATE commerce.orders SET business_purchase='{"location_id":"71","terms":30,"deposit_percent":25,"deposit_amount":"5.95","balance_amount":"17.85"}' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/orders/%d/company-deposit", id)
	body := func(action string) string {
		return fmt.Sprintf(`{"key":%q,"expected_version":%q,"action":%q}`, uuid.NewString(), s.version(id), action)
	}
	operations := func(as who) map[string]any {
		t.Helper()
		return s.want(s.call(as, "GET", fmt.Sprintf("/api/v1/orders/%d/operations", id), ""), 200, "").data()
	}
	receive := body("receive")
	writer := staff(s.store, "orders.read", "orders.write")
	reader := staff(s.store, "orders.read")
	if operations(reader)["can_receive_deposit"] == true || operations(writer)["can_receive_deposit"] != true {
		t.Fatal("incorrect deposit action for role")
	}
	s.want(s.call(reader, "POST", path, receive), 403, "permission_required")
	s.want(s.call(s.owner, "POST", path, body("charge")), 422, "")
	s.want(s.call(s.owner, "POST", path, receive[:len(receive)-1]+`,"amount":"1.00"}`), 422, "")
	if out := s.want(s.call(writer, "POST", path, receive), 200, "").data(); out["status"] != "saved" {
		t.Fatal(out)
	}
	if operations(writer)["can_return_deposit"] == true || operations(s.owner)["can_return_deposit"] != true {
		t.Fatal("return requires refund permission")
	}
	giveBack := body("return")
	s.want(s.call(writer, "POST", path, giveBack), 403, "permission_required")
	if out := s.want(s.call(s.owner, "POST", path, giveBack), 200, "").data(); out["status"] != "saved" {
		t.Fatal(out)
	}
}
