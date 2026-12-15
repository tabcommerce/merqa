package customdata

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// ErrCustomerAuthority: customer documents cannot be opened because the edit token has no signing key.
var ErrCustomerAuthority = errors.New("customer identity authority unavailable")

// Sign the identity seen at read time, independent of the ordinary schema and
// value revisions. Zero names the absence of a document, never a saved row.
func (w Metaobjects) customerEditToken(p sqlc.NativeCustomDocumentParams, docID int64) string {
	m := hmac.New(sha256.New, []byte(w.CursorRoot))
	m.Write([]byte("merqa:customdata:customer-edit:v1\x00"))

	m.Write(p.SourceID[:])
	m.Write([]byte(number(p.OwnerID) + ":" + number(docID)))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}
