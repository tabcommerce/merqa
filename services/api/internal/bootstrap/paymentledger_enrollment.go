package bootstrap

import (
	"crypto/ed25519"
	"net/http"

	ledgerhttp "tabcommerce.io/api/internal/http/routes/paymentledger"
	"tabcommerce.io/api/internal/modules/paymentledger"
)

func registerEnrollment(mux *http.ServeMux, g paymentledger.Grants, key ed25519.PublicKey, testAdapter bool) {
	if testAdapter || len(key) != ed25519.PublicKeySize {
		return
	}
	s := paymentledger.NewEnrollment(g, key, func(provider, mode string) paymentledger.EnrollmentProvider {
		return enrollmentProvider(provider, mode, g.Key)
	})
	for _, op := range []string{"start", "finish", "cancel", "status", "revoke", "activate", "disable"} {
		mux.Handle("POST "+paymentledger.EnrollmentPath+op, ledgerhttp.ServeEnrollment(s, op))
	}
}
