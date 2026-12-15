// Package checkout embeds the trusted checkout surface shared by local and hosted pages: the Go
// shell (checkout.html) and the page and <merqa-payment> bundles built from packages/web/checkout.
package checkout

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"html/template"
)

//go:embed checkout.html
var html string

// Script and Style are the platform checkout page, served under /__merqa/checkout.{js,css}.
//
//go:embed dist/checkout.js
var Script []byte

//go:embed dist/checkout.css
var Style []byte

var Template = template.Must(template.New("checkout").Parse(html))

func HTMLDigest() string { sum := sha256.Sum256([]byte(html)); return hex.EncodeToString(sum[:]) }

//go:embed dist/receipt.js
var ReceiptScript []byte

var ReceiptVersion = version(ReceiptScript)
