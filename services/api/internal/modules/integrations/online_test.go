package integrations

import (
	"slices"
	"testing"
)

func TestOnlineScopeIntersection(t *testing.T) {
	granted := []string{"support.read", "support.reply", "orders.write", "forms.read", "orders.read"}
	for _, tc := range []struct {
		role              string
		permissions, want []string
	}{
		{"owner", nil, granted},
		{"custom", []string{"support.read", "support.reply"}, nil},
		{"custom", []string{"external_apps.use", "support.reply"}, nil},
		{"custom", []string{"external_apps.use", "support.read"}, []string{"support.read"}},
		{"custom", []string{"external_apps.use", "support.read", "support.reply", "orders.write", "orders.read"}, []string{"support.read", "support.reply", "orders.read"}},
		{"staff", []string{"external_apps.use", "support.read"}, nil},
	} {
		if got := InteractiveScopes(granted, tc.role, tc.permissions); !slices.Equal(got, tc.want) {
			t.Errorf("%s %v got %v, want %v", tc.role, tc.permissions, got, tc.want)
		}
	}
	for _, op := range []string{"integrationSubscribeSupport", "integrationUnsubscribeSupport", "mcp.events", "integrationListWebhooks", "integrationGetAppMetafield"} {
		scope := ""
		if op == "integrationSubscribeSupport" || op == "integrationUnsubscribeSupport" {
			scope = "support.read"
		}
		if onlineOperation(scope, op) {
			t.Errorf("online permission leaked to %s", op)
		}
	}
}
