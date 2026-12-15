package bootstrap

import (
	"testing"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/storefront/internal/svc"
)

// Every edition's intake asks the apps consumer, with its store check, before dropping a store topic.
func TestIntakeRegistersTheAppsConsumer(t *testing.T) {
	saved := platformevents.Consumers
	t.Cleanup(func() { platformevents.Consumers = saved })
	registerAppsConsumer(&svc.ServiceContext{})
	for _, c := range platformevents.Consumers {
		if c.Name == "apps" && c.Interested != nil {
			return
		}
	}
	t.Fatalf("consumers: %v", platformevents.Names())
}
