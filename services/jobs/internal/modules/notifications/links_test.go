package notifications

import (
	"testing"

	"github.com/google/uuid"

	domain "tabcommerce.io/domain/notifications"
)

// Staff links open the order and payment settings in the Merqa admin; without an origin Woo's own pages stay.
func TestAdminLinks(t *testing.T) {
	store := uuid.MustParse("f5d75135-c16b-4e2a-b80f-7245bd5d198d")
	vars := map[string]any{"order": map[string]any{"id": "270", "admin_url": "https://woo.example/wp-admin/edit"}, "gateway_settings_url": "https://woo.example/wp-admin/settings"}
	domain.AdminLinks(vars, "https://admin.merqa.app/", store)
	if got := vars["order"].(map[string]any)["admin_url"]; got != "https://admin.merqa.app/orders/270" {
		t.Fatal(got)
	}
	if got := vars["gateway_settings_url"]; got != "https://admin.merqa.app/settings/payments" {
		t.Fatal(got)
	}
	kept := map[string]any{"order": map[string]any{"id": "270", "admin_url": "https://woo.example/wp-admin/edit"}}
	domain.AdminLinks(kept, "", store)
	if kept["order"].(map[string]any)["admin_url"] != "https://woo.example/wp-admin/edit" {
		t.Fatal("Woo link replaced without an admin origin")
	}
	domain.AdminLinks(map[string]any{"code": "1"}, "https://admin.merqa.app", store) // no order, no gateway: nothing to point
}
