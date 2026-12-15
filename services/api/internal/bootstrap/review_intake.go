package bootstrap

import (
	"tabcommerce.io/api/internal/modules/reviews"
	"tabcommerce.io/api/internal/svc"
	model "tabcommerce.io/domain/reviews"
)

// ReviewIntake is the store's buyer review intake for the Storefront of the same process: reviews
// are written to the store's own records, and photos and video go to private staging when the
// review bucket is configured (without one, a buyer writes text only).
func ReviewIntake(sc *svc.ServiceContext) model.BuyerIntake {
	intake := reviews.BuyerIntake{DB: sc.DB, Private: sc.Config.ReviewObjects}
	if sc.DB != nil && sc.Config.ReviewObjects.Bucket != "" {
		issuer := reviewMediaIssuer(sc, sc.Config.ReviewObjects)
		intake.Media = &issuer
	}
	return intake
}
