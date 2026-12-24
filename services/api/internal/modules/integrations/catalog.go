package integrations

import "slices"

// Scopes are the catalog scopes: explicit, none implies another (public-admin-api.md "Scopes").
var Scopes = []string{"products.read", "products.write", "inventory.read", "inventory.write", "collections.read", "collections.write", "discounts.read", "discounts.write"}

// These scopes expose store resources to owner-created credentials.
var commerceScopes = []string{"purchase_contracts.read", "forms.read", "markets.read", "orders.read", "orders.write", "shipments.write", "recoveries.read", "recoveries.write", "subscriptions.read", "customers.read", "customers.write", "reviews.read", "reviews.write", "reviews.settings", "support.read", "support.reply"}

// OwnerScopes is every published scope: what an owner may grant an integration. The database check
// constraint admits the same values for an owner's integration.
var OwnerScopes = slices.Concat(Scopes, commerceScopes)

// Topic is an event topic an integration's webhook may hold and the scope its integration needs for it:
// a delivery carries identities only, and the receiver reads the resource with that scope.
type Topic struct {
	Topic string `json:"topic"`
	Scope string `json:"scope"`
}

// Topics is every published topic (application-events.md "Topics"). catalog.sync_required and the
// owner's test notification are delivered to every active webhook and are not chosen.
var Topics = []Topic{
	{"support.alert", "support.read"},
	{"form.submitted", "forms.read"},
	{"product.changed", "products.read"}, {"product.deleted", "products.read"},
	{"inventory.changed", "inventory.read"},
	{"collection.changed", "collections.read"}, {"collection.deleted", "collections.read"},
	{"discount.changed", "discounts.read"}, {"discount.deleted", "discounts.read"},
	{"order.created", "orders.read"}, {"order.paid", "orders.read"}, {"order.fulfilled", "orders.read"}, {"order.cancelled", "orders.read"}, {"order.refunded", "orders.read"},
	{"checkout.abandoned", "recoveries.read"},
	{"purchase_contract.activated", "purchase_contracts.read"},
	{"purchase_contract.renewed", "purchase_contracts.read"},
	{"purchase_contract.attention", "purchase_contracts.read"},
	{"purchase_contract.skipped", "purchase_contracts.read"},
	{"purchase_contract.paused", "purchase_contracts.read"},
	{"purchase_contract.cancelled", "purchase_contracts.read"},
	{"subscription.changed", "subscriptions.read"}, {"withdrawal.received", "orders.read"},
	{"product.viewed", "subscriptions.read"}, {"cart.added", "subscriptions.read"},
}

// topicScope is the scope a topic needs; known is false for a topic that is not published.
func topicScope(topic string) (scope string, known bool) {
	for _, t := range Topics {
		if t.Topic == topic {
			return t.Scope, true
		}
	}
	return "", false
}

// Limits of one store's integrations.
const (
	// MaxIntegrations bounds the integrations that are neither revoked nor expired.
	MaxIntegrations = 50
	// MaxWebhooks counts every webhook identity of a store, removed ones included, until they are pruned.
	MaxWebhooks = 200
	// MaxActiveWebhooks bounds the webhooks that receive events at once.
	MaxActiveWebhooks = 50
	// MaxLifetimeDays is the longest a key may live: every key carries an expiry (public-admin-api.md
	// "Expiry"); rotation renews it.
	MaxLifetimeDays = 3650
)

// Catalog is what an owner chooses from when creating or changing an integration.
type Catalog struct {
	Scopes            []string `json:"scopes"`
	Topics            []Topic  `json:"topics"`
	MaxIntegrations   int      `json:"max_integrations"`
	MaxActiveWebhooks int      `json:"max_active_webhooks"`
	MaxLifetimeDays   int      `json:"max_lifetime_days"`
}

// PublishedCatalog is every scope and topic open to an owner's integration.
func PublishedCatalog() Catalog {
	return Catalog{Scopes: slices.Clone(OwnerScopes), Topics: slices.Clone(Topics), MaxIntegrations: MaxIntegrations, MaxActiveWebhooks: MaxActiveWebhooks, MaxLifetimeDays: MaxLifetimeDays}
}
