package paymentledger

import "encoding/base64"

func enrollmentProof(provider string, b EnrollmentFinish) (string, bool) {
	if (provider != "stripe" && provider != "paypal") || b.Code != "" || len(b.Sealed) > 4096 {
		return "", false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(b.Sealed)
	return b.Sealed, err == nil && len(raw) > 48
}
