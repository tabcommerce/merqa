// Package nativesource names the one source a store's own rows are written under. Tables that still carry
// an origin_key or a source_id column (both are removed with store_id) hold exactly these values for every
// row, whichever service writes it: the Admin API, Storefront and Jobs must all take them from here and
// never derive their own, or one table ends up holding two id spaces.
package nativesource

import (
	"crypto/sha256"

	"github.com/google/uuid"
)

// OriginKey is the origin_key of the store's rows: sha256("native:" + store id), 32 bytes. In SQL the same
// value is sha256(convert_to('native:' || store_id::text, 'UTF8')).
func OriginKey(store uuid.UUID) []byte {
	sum := sha256.Sum256([]byte("native:" + store.String()))
	return sum[:]
}

// ID is the source_id of the store's rows: the store's own id.
func ID(store uuid.UUID) uuid.UUID { return store }
