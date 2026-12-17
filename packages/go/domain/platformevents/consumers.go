// Package platformevents names the consumers of the platform event bus and what each wants, so intake,
// subscribers and cleanup share one list (platform-events.md "Consumption and cleanup").
package platformevents

import (
	"context"

	"github.com/google/uuid"

	"tabcommerce.io/domain/notifications"
)

// Origin says where the action behind an event started (platform-events.md "Envelope"): platform for a
// platform request or a platform-origin order, woo for everything started on the WordPress side.
const (
	OriginPlatform = "platform"
	OriginWoo      = "woo"
)

// Event is what a consumer's interest may look at.
type Event struct {
	StoreID    uuid.UUID
	Type       string
	Origin     string
	Kind       string
	ResourceID string
	Changes    map[string]string
}

// Consumer is one bus consumer group and the events it wants kept. Wants is a rule on the event alone;
// Interested, when set, is a store-dependent check (indexed reads) asked only for events Wants accepts.
type Consumer struct {
	Name       string
	Wants      func(Event) bool
	Interested func(context.Context, Event) (bool, error)
}

// With is the consumer with the store-dependent check its edition's intake makes.
func (c Consumer) With(interested func(context.Context, Event) (bool, error)) Consumer {
	c.Interested = interested
	return c
}

// OrderMailTemplate maps native lifecycle events to the store's configured template.
func OrderMailTemplate(e Event) string {
	if e.Origin != OriginPlatform || e.Kind != "order" {
		return ""
	}
	switch e.Type {
	case "order.created":
		return "new_order"
	case "order.paid":
		return "customer_processing_order"
	case "order.refunded":
		return "customer_refunded_order"
	case "shipment.created":
		return "customer_fulfillment_created"
	}
	return ""
}

var Notifications = Consumer{Name: "notifications", Wants: func(e Event) bool {
	if OrderMailTemplate(e) != "" {
		return true
	}
	template := e.Changes["template"]
	if template == "" {
		return false
	}
	_, ok := notifications.Default(template)
	return ok
}}

// Klaviyo handles native order, customer and consented visitor events.
var Klaviyo = Consumer{Name: "klaviyo", Wants: func(e Event) bool {
	return e.Origin == OriginPlatform && KlaviyoTopic(e.Type)
}}

func KlaviyoTopic(topic string) bool {
	switch topic {
	case "order.placed", "order.created", "order.paid", "order.fulfilled", "product.viewed", "cart.added", "customer.created", "customer.updated":
		return true
	}
	return false
}

// MarketDirectory redelivers a store's runtime copy when its Bridge reports a change of a Woo setting the
// storefront market directory reads (market-inheritance.md "Directory"): the shop currency, the home country
// or the site language. The Bridge then answers the directory computed with the new value. Every edition.
var MarketDirectory = Consumer{Name: "market_directory", Wants: func(e Event) bool {
	return e.Type == "shop.settings_changed" && DirectoryInput(e.Changes["field"])
}}

// DirectoryInput reports whether a shop.settings_changed field is a Woo setting the market directory reads.
func DirectoryInput(field string) bool {
	return field == "woocommerce_currency" || field == "woocommerce_default_country" || field == "WPLANG"
}

// PurchaseTopic recognizes only merchant-facing purchase events. Changes
// to addresses, payment methods and consent are private audit entries.
func PurchaseTopic(topic string) bool {
	switch topic {
	case "purchase_contract.activated", "purchase_contract.renewed", "purchase_contract.attention",
		"purchase_contract.skipped", "purchase_contract.paused", "purchase_contract.cancelled":
		return true
	}
	return false
}

// Apps fans store topics out to custom applications and installed apps
// (application-events.md "Which events are delivered"): topics started on the platform, or the platform's
// own. Every edition registers it; intake adds its store check (With) for an entitled subscriber.
var Apps = Consumer{Name: "apps", Wants: func(e Event) bool {
	if e.Type == "catalog.sync_required" {
		return true
	}
	if e.Origin != OriginPlatform {
		return false
	}
	if PurchaseTopic(e.Type) {
		return e.Kind == "purchase_contract"
	}
	switch e.Type {
	case "form.submitted", "product.changed", "product.deleted", "inventory.changed", "collection.changed", "collection.deleted", "discount.changed", "discount.deleted", "withdrawal.received", "checkout.abandoned", "order.created", "order.paid", "order.fulfilled", "order.cancelled", "order.refunded", "product.viewed", "cart.added", "subscription.changed":
		return true
	}
	return false
}}

// Consumers is every registered group; an event none of them wants is dropped at intake. The core
// registers notifications and the market directory; an edition adds its own consumers with Register before
// serving.
var Consumers = []Consumer{Notifications, MarketDirectory}

// Register adds an edition's consumer once. Intake, the subscribers and cleanup of the same process
// then see it; a consumer registered where nobody subscribes would hold back cleanup.
func Register(c Consumer) {
	for _, existing := range Consumers {
		if existing.Name == c.Name {
			return
		}
	}
	Consumers = append(Consumers, c)
}

// Wanted reports whether any registered consumer wants the event. A store check that fails is not an
// answer: the caller does not acknowledge the event, and its sender retries.
func Wanted(ctx context.Context, e Event) (bool, error) {
	for _, c := range Consumers {
		if !c.Wants(e) {
			continue
		}
		if c.Interested == nil {
			return true, nil
		}
		ok, err := c.Interested(ctx, e)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

// Names is the registered groups, which bus cleanup waits for.
func Names() []string {
	out := make([]string, 0, len(Consumers))
	for _, c := range Consumers {
		out = append(out, c.Name)
	}
	return out
}

// Channels consumes only a reference to a consented checkout purchase.
var Channels = Consumer{Name: "channels", Wants: func(e Event) bool { return e.Type == "order.conversion" && e.Kind == "order" }}

func VisitorTopic(topic string) bool { return topic == "product.viewed" || topic == "cart.added" }
