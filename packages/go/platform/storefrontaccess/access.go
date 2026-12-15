// Package storefrontaccess derives the existing store-specific access cookie.
package storefrontaccess

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"

	"github.com/google/uuid"
)

const SecureCookie = "__Host-merqa_storefront_access"

func Value(store uuid.UUID, token []byte) string {
	mac := hmac.New(sha256.New, token)
	mac.Write([]byte("merqa-storefront-access:" + store.String()))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
