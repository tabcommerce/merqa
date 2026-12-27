package team

import (
	"os"
	"slices"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/products"
)

func TestRolePermissions(t *testing.T) {
	for _, tc := range []struct {
		role         string
		grants       []string
		want, denied []string
	}{
		{"staff", nil, []string{"products.write", "orders.write", "customers.write"}, []string{"orders.refund", "products.delete", "settings.manage", "team.manage"}},
		{"staff", []string{"orders.refund", "products.delete"}, []string{"orders.refund", "products.delete"}, []string{"settings.manage"}},
		{"marketer", nil, []string{"products.read", "discounts.write", "analytics.read"}, []string{"customers.read", "orders.read", "products.write"}},
		{"designer", nil, []string{"themes.write", "content.write"}, []string{"customers.read", "orders.read", "settings.manage"}},
		{"developer", nil, []string{"themes.write", "markets.write", "definitions.write"}, []string{"customers.read", "orders.read", "settings.manage"}},
	} {
		t.Run(tc.role, func(t *testing.T) {
			got, err := Permissions(tc.role, tc.grants)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range tc.want {
				if !slices.Contains(got, p) {
					t.Errorf("missing %s", p)
				}
			}
			for _, p := range tc.denied {
				if slices.Contains(got, p) {
					t.Errorf("unexpected %s", p)
				}
			}
		})
	}
	for _, tc := range []struct {
		role   string
		grants []string
	}{{"invented", nil}, {"staff", []string{"team.manage"}}, {"designer", []string{"orders.refund"}}, {"marketer", []string{"products.delete"}}} {
		if _, err := Permissions(tc.role, tc.grants); err == nil {
			t.Errorf("accepted invalid role/grants: %+v", tc)
		}
	}
	for _, tc := range []struct{ op, kind, owner, want string }{
		{"customDataFieldsReindex", "", "", "definitions.write"},
		{"listThemeCatalog", "", "", "themes.read"}, {"getThemeCatalogCover", "", "", "themes.read"},
		{"resolveOrderRefundRestock", "", "", "orders.write"},
		{"refundOrder", "", "", "orders.refund"}, {"trashProduct", "", "", "products.delete"},
		{"getOrderEmailDeliverability", "", "", "settings.manage"}, {"getShipping", "", "", "settings.manage"}, {"changeShipping", "", "", "settings.manage"},
		{"setProductInventory", "", "", "products.write"}, {"updateInventorySettings", "", "", "settings.manage"},
		{"updateContent", "brands", "", "products.write"}, {"updateContent", "articles", "", "content.write"},
		{"customDataMetafieldsGet", "", "customer", "customers.read"}, {"customDataMetafieldsPatch", "", "order", "orders.write"},
	} {
		p, known := Required(tc.op, tc.kind, tc.owner)
		if !known || p != tc.want {
			t.Errorf("%s/%s/%s: %q %v", tc.op, tc.kind, tc.owner, p, known)
		}
	}
	if _, known := Required("futureUnclassifiedWrite", "", ""); known {
		t.Fatal("unknown operation allowed")
	}
}

func TestScheduledThemePermissions(t *testing.T) {
	for op, want := range map[string]string{"scheduleThemePublication": "themes.write", "cancelThemeSchedule": "themes.write", "listThemeSchedules": "themes.read", "getThemeSchedule": "themes.read"} {
		got, known := Required(op, "", "")
		if !known || got != want {
			t.Fatalf("%s permission %q %v", op, got, known)
		}
	}
	staff, e := Permissions("staff", nil)
	if e != nil {
		t.Fatal(e)
	}
	if slices.Contains(staff, "themes.write") {
		t.Fatal("staff can schedule publications")
	}
}

func TestIntegrationManagementPermissions(t *testing.T) {
	for _, operation := range []string{"createIntegrationToken", "listIntegrationTokens", "getIntegrationToken", "revokeIntegrationToken", "deleteIntegrationToken", "listIntegrationRequests", "commandApplication", "pauseApplication", "removeApplication",
		"getIntegrationCatalog", "createIntegration", "updateIntegration", "rotateIntegration", "revokeIntegration", "deleteIntegration", "commandWebhook", "resumeWebhook", "testWebhook", "retryWebhookDelivery"} {
		permission, known := Required(operation, "", "")
		if !known || permission != "integrations.manage" {
			t.Errorf("%s: %q %v", operation, permission, known)
		}
		for role := range roleCapabilities {
			grants, err := Permissions(role, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, grant := range grants {
				if grant == permission {
					t.Errorf("%s can manage persistent credentials", role)
				}
			}
		}
	}
}

func TestCheckoutRecoveryPermissions(t *testing.T) {
	for operation, want := range map[string]string{"listCheckoutRecoveries": "orders.read", "getCheckoutRecovery": "orders.read", "issueCheckoutRecoveryLink": "orders.write", "revokeCheckoutRecoveryLink": "orders.write", "dismissCheckoutRecovery": "orders.write"} {
		got, known := Required(operation, "", "")
		if !known || got != want {
			t.Errorf("%s: %q %v", operation, got, known)
		}
	}
}

// The built-in Shippo routes are retired (the Shippo app replaces them): no permission admits them.
func TestLegacyShippoOperationsAreRetired(t *testing.T) {
	for _, op := range []string{"getShippoSettings", "saveShippoSettings", "listShippoLabels", "quoteShippoLabel", "purchaseShippoLabel", "refreshShippoLabel", "attachShippoTransaction"} {
		if got, ok := Required(op, "", ""); ok {
			t.Errorf("%s is still permitted by %s", op, got)
		}
	}
	raw, err := os.ReadFile("../../../../../packages/contracts/openapi/admin-api.openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "/api/v1/shippo") || strings.Contains(string(raw), "ShippoLabel") {
		t.Error("the exported Admin contract still has Shippo operations")
	}
}

// The translation workbench cannot open without the market languages (team.md: marketer and designer translate).
func TestTranslatorRolesReadMarketsWithoutWritingThem(t *testing.T) {
	for _, role := range []string{"marketer", "designer"} {
		got, err := Permissions(role, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(got, "translations.write") || !slices.Contains(got, "markets.read") {
			t.Errorf("%s must translate and read the market languages: %v", role, got)
		}
		if slices.Contains(got, "markets.write") {
			t.Errorf("%s must not manage markets: %v", role, got)
		}
	}
	if staff, _ := Permissions("staff", nil); slices.Contains(staff, "markets.read") || slices.Contains(staff, "translations.write") {
		t.Errorf("staff neither translates nor reads markets: %v", staff)
	}
	for op, want := range map[string]string{"getMarkets": "markets.read", "getMarketReadiness": "markets.read", "saveMarkets": "markets.write", "listTranslations": "translations.write"} {
		if p, known := Required(op, "", ""); !known || p != want {
			t.Errorf("%s requires %q, %v; want %s", op, p, known, want)
		}
	}
}

// The performance report describes the merchant's server; like the connection it belongs to, it is the owner's.
func TestStorePerformanceIsOwnerOnly(t *testing.T) {
	permission, known := Required("getStorePerformance", "", "")
	if !known || permission != "settings.manage" {
		t.Fatalf("getStorePerformance requires %q (known %v); want settings.manage", permission, known)
	}
	for role := range roleCapabilities {
		permissions, err := Permissions(role, nil)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(permissions, "settings.manage") {
			t.Errorf("%s holds settings.manage", role)
		}
	}
	// A custom role cannot select it either.
	if _, err := Selection([]string{"settings.manage"}); err == nil {
		t.Error("settings.manage is selectable for a custom role")
	}
}

// Rotating the connection's keys is the owner's alone (docs/plan/2026-11-27-connection-key-rotation.md).
func TestConnectionKeyRotationIsOwnerOnly(t *testing.T) {
	for _, operation := range []string{"rotateStoreConnectionKeys", "rotateStoreConnection"} {
		if permission, known := Required(operation, "", ""); !known || permission != "settings.manage" {
			t.Fatalf("%s requires %q (known %v); want settings.manage", operation, permission, known)
		}
	}
	for role := range roleCapabilities {
		if permissions, _ := Permissions(role, nil); slices.Contains(permissions, "settings.manage") {
			t.Errorf("%s holds settings.manage", role)
		}
	}
	if _, err := Selection([]string{"settings.manage"}); err == nil {
		t.Error("settings.manage is selectable for a custom role")
	}
}

// Permanent deletes need products.delete, not only products.write: deleting
// variations (an updateVariations request with deletes). Editing variations does not.
func TestDeletingVariationsNeedsDeleteGrant(t *testing.T) {
	if p, _ := Required("updateVariations", "", ""); p != "products.write" {
		t.Fatalf("updateVariations needs %q", p)
	}
	deletes := products.VariationsChange{Delete: []int64{7}}
	edits := products.VariationsChange{Update: []products.VariationInput{{ID: 7}}}
	staff, _ := Permissions("staff", nil)
	granted, _ := Permissions("staff", []string{"products.delete"})
	custom, _ := CustomPermissions([]string{"products.write"})
	for _, tc := range []struct {
		name      string
		access    accounts.Access
		canDelete bool
	}{
		{"staff", accounts.Access{Role: "staff", Permissions: staff}, false},
		{"custom role with products.write", accounts.Access{Role: "custom", Permissions: custom}, false},
		{"staff with the delete grant", accounts.Access{Role: "staff", Permissions: granted}, true},
		{"owner", accounts.Access{Role: "owner"}, true},
	} {
		if got := tc.access.Can(deletes.Permission()); got != tc.canDelete {
			t.Errorf("%s deleting variations: %v", tc.name, got)
		}
		if !tc.access.Can(edits.Permission()) {
			t.Errorf("%s editing variations refused", tc.name)
		}
	}
}

func TestWithdrawalInboxPermissions(t *testing.T) {
	for op, want := range map[string]string{"listUnmatchedWithdrawals": "orders.read", "handleUnmatchedWithdrawal": "orders.write"} {
		got, ok := Required(op, "", "")
		if !ok || got != want {
			t.Fatalf("%s requires %q (%v)", op, got, ok)
		}
	}
}

// A member who may read orders but not change them sees the payment situations and cannot mark one handled
// (payment-attention.md "Mark as handled").
func TestPaymentAttentionPermissions(t *testing.T) {
	for op, want := range map[string]string{"getOrder": "orders.read", "queryOrderWorkspace": "orders.read", "handleOrderPaymentAttention": "orders.write"} {
		got, ok := Required(op, "", "")
		if !ok || got != want {
			t.Fatalf("%s requires %q (%v)", op, got, ok)
		}
	}
}

func TestSystemUpdatesAreOwnerOnly(t *testing.T) {
	for _, op := range []string{"getSystemUpdates", "requestSystemUpdate"} {
		if permission, known := Required(op, "", ""); !known || permission != "settings.manage" {
			t.Errorf("%s requires %q (known %v), want owner-only settings.manage", op, permission, known)
		}
	}
}

func TestSeparateThemeCodeGrants(t *testing.T) {
	developer, _ := Permissions("developer", nil)
	designer, _ := Permissions("designer", nil)
	if !slices.Contains(developer, "themes.code") || slices.Contains(designer, "themes.code") {
		t.Fatal("unexpected theme code permissions", developer, designer)
	}
	if _, err := Selection([]string{"themes.code"}); err == nil {
		t.Fatal("code editing requires theme editing")
	}
	if _, err := Selection([]string{"themes.write", "themes.code"}); err != nil {
		t.Fatal(err)
	}
}
