package bootstrap

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
)

func TestPaymentProcessSeparatesRenewalSignatures(t *testing.T) {
	t.Setenv("PAYMENTS_POSTGRES_DSN", "invalid")
	t.Setenv("PAYMENTS_DB_ROLE", "payments")
	for _, key := range []string{"ADMIN_PAYMENTS_SIGNING_SEED", "STOREFRONT_PAYMENTS_SIGNING_SEED", "SEALING_KEY", "SEALING_KEY_PREVIOUS", "PAYMENTS_STOREFRONT_VERIFY_KEY", "PAYMENTS_ADMIN_VERIFY_KEY", "PAYMENTS_SEALING_KEY"} {
		t.Setenv(key, "")
	}
	t.Setenv("JOBS_PAYMENTS_SIGNING_SEED", "fixture")
	if err := RunPayments(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "Jobs signing seed") {
		t.Fatal("accepted a worker seed", err)
	}
	t.Setenv("JOBS_PAYMENTS_SIGNING_SEED", "")
	pub, _, _ := ed25519.GenerateKey(nil)
	encoded := base64.StdEncoding.EncodeToString(pub)
	t.Setenv("PAYMENTS_JOBS_VERIFY_KEY", encoded)
	for _, name := range []string{"PAYMENTS_ADMIN_VERIFY_KEY", "PAYMENTS_STOREFRONT_VERIFY_KEY"} {
		t.Setenv(name, encoded)
		if err := RunPayments(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "PAYMENTS_JOBS_VERIFY_KEY") {
			t.Fatal("accepted a shared signer", err)
		}
		t.Setenv(name, "")
	}
	if err := RunPayments(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "PAYMENTS_SEALING_KEY") {
		t.Fatal("independent key rejected", err)
	}
}
