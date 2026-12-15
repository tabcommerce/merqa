// Package runtime embeds trusted preview UI: the CLI preview bar (preview.js)
// and the editor bridge (editor-bridge.js) shared by Storefront and CLI
// editor previews. It has no device credentials.
package runtime

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"sync"
	"tabcommerce.io/domain/storefront/account"
	"tabcommerce.io/domain/storefront/checkout"
)

//go:embed preview.js
var JavaScript []byte

// BuildID also covers the trusted checkout and account center UI that previews must share.
var buildID = sync.OnceValue(calculateBuildID)

func BuildID() string { return buildID() }
func calculateBuildID() string {
	sum := sha256.New()
	sum.Write(JavaScript)
	sum.Write(checkout.Script)
	sum.Write(checkout.Style)
	sum.Write([]byte(checkout.HTMLDigest()))
	sum.Write(account.Script)
	sum.Write(account.Style)
	sum.Write([]byte(account.ShellDigest()))
	return hex.EncodeToString(sum.Sum(nil))
}
