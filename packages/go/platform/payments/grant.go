package payments

import "encoding/json"

// Grant is the original enrollment material. Shared platform credentials are
// supplied to a client separately, never stored in the merchant's envelope.
type Grant struct {
	Merchant
	Issuer, Credential, VerifiedHost string
	// Renewal exchanges an expiring Credential under the same authorization.
	Renewal string
}

func (g Grant) Valid() bool {
	if g.Provider == "paypal" {
		var c paypalCredential
		return g.Merchant.valid() && validPayPalHost(g.VerifiedHost) && g.Issuer == "" && g.Renewal == "" && json.Unmarshal([]byte(g.Credential), &c) == nil && c.valid()
	}
	return g.Merchant.valid() && g.Provider == "stripe" && reference(g.Account, "acct_") && reference(g.Credential, "rk_"+g.Mode+"_") && g.Issuer == "" && g.VerifiedHost == "" && g.Renewal == ""
}
