package payments

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
)

type CheckoutKey struct {
	Store             uuid.UUID
	Checkout          string
	Revision, Attempt int64
}
type FrozenCheckout struct {
	TenderDigest    string
	Quote           checkoutwire.PrepareQuote
	Fingerprint     string
	Issued, Expires time.Time
	Minor           int64
	Scale           int
}
type CheckoutIntent struct {
	Store                    uuid.UUID
	Checkout                 string
	Revision, Attempt        int64
	Source                   string
	Generation               int64
	Quote, Inventory         json.RawMessage
	Consent                  *CheckoutConsent
	Change, Prepare          uuid.UUID
	AbandonAt                time.Time
	Provider, Mode, Merchant string
	ConnectionGeneration     int64
}
type CheckoutConsent struct {
	Subject uuid.UUID
	Version int64
	Purpose string
	Granted bool
}

func CheckoutTenderDigest(method string) string {
	b := sha256.Sum256([]byte("merqa-checkout-tender-v1\x00" + method))
	return hex.EncodeToString(b[:])
}
