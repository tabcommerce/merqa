// Package account embeds the platform customer account center: the trusted
// shell page and the single-page app built from packages/web/customer-account
// (packages/contracts/customer-account-pages.md). The hosted Storefront and
// `merqa theme dev` serve the same files.
package account

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"html/template"
)

//go:embed shell.html
var shell string

// Script and Style are the built SPA (dist/ is generated; `pnpm verify` checks it is fresh).
//
//go:embed dist/account.js
var Script []byte

//go:embed dist/account.css
var Style []byte

var Template = template.Must(template.New("account").Parse(shell))

var (
	ScriptVersion = version(Script)
	StyleVersion  = version(Style)
)

func version(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:6])
}

// ShellDigest identifies the shell page (part of the developer runtime build).
func ShellDigest() string { sum := sha256.Sum256([]byte(shell)); return hex.EncodeToString(sum[:]) }
