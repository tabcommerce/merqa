package bootstrap

import (
	"tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/sealedbox"
)

func enrollmentProvider(provider, mode string, key *sealedbox.PrivateKey) paymentledger.EnrollmentProvider {
	if provider == "paypal" {
		return payments.PayPalEnrollment{Key: key}
	}
	if provider != "stripe" {
		return nil
	}
	return payments.RestrictedEnrollment{Key: key}
}
