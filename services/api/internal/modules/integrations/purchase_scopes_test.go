package integrations

import (
	"slices"
	"testing"
)

func TestPurchaseScopesDoNotGrantNewsletterAccess(t *testing.T) {
	const contracts = "purchase_contracts.read"
	const marketing = "subscriptions.read"
	for _, scope := range []string{contracts, marketing} {
		got, ok := ownerScopes([]string{scope})
		if !ok || !slices.Equal(got, []string{scope}) {
			t.Fatalf("grant %s also gave %v", scope, got)
		}
	}
	for _, event := range []string{"activated", "renewed", "attention", "skipped", "paused", "cancelled"} {
		if got, ok := topicScope("purchase_contract." + event); !ok || got != contracts {
			t.Errorf("wrong scope for purchase event %s: %q", event, got)
		}
	}
	for _, event := range []string{"subscription.changed", "product.viewed", "cart.added"} {
		if got, ok := topicScope(event); !ok || got != marketing {
			t.Errorf("wrong scope for marketing event %s: %q", event, got)
		}
	}
	if _, ok := ownerScopes([]string{"purchase_contracts.write"}); ok {
		t.Error("accepted a purchase write scope")
	}
}
