package bootstrap

import (
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/storefront/internal/modules/webhookinterest"
	"tabcommerce.io/storefront/internal/svc"
)

// registerAppsConsumer has intake ask the apps consumer (application-events.md "Which events are
// delivered"): the store's custom applications and installed apps.
func registerAppsConsumer(sc *svc.ServiceContext) {
	platformevents.Register(platformevents.Apps.With((&webhookinterest.Interest{DB: sc.DB, Now: sc.Now}).Interested))
}
