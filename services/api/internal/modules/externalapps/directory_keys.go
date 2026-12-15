package externalapps

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"regexp"
	"strings"

	"filippo.io/edwards25519"
)

// Set only by go build -ldflags -X. Validate before main, even when the API
// router is lazy or this process has no directory URL.
var directoryKeyList string
var directoryKeyID = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)
var trustedDirectoryKeys = mustDirectoryKeys(directoryKeyList)

func mustDirectoryKeys(list string) map[string]ed25519.PublicKey {
	keys := make(map[string]ed25519.PublicKey)
	if list == "" {
		return keys
	}
	for item := range strings.SplitSeq(list, ",") {
		id, encoded, ok := strings.Cut(item, "=")
		if !ok || !directoryKeyID.MatchString(id) || keys[id] != nil {
			panic("invalid or duplicate directory key ID in engine build")
		}
		key, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil || len(key) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(key) != encoded {
			panic("invalid base64 Ed25519 directory public key in engine build")
		}
		// Reject noncanonical points and small-order keys at the trust boundary.
		point, err := new(edwards25519.Point).SetBytes(key)
		if err != nil || !bytes.Equal(point.Bytes(), key) || point.MultByCofactor(point).Equal(edwards25519.NewIdentityPoint()) == 1 {
			panic("invalid Ed25519 directory public key in engine build")
		}
		keys[id] = key
	}
	return keys
}
