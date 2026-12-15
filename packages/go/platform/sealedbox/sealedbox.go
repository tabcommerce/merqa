// Package sealedbox seals connection secrets so only the service holding
// the matching private key can open them (architecture §3: Woo credentials
// open only in API/Jobs; the storefront Bridge secret only in Storefront).
// It uses NaCl anonymous sealed boxes (X25519 + XSalsa20-Poly1305): the
// writer needs only the reader's public key.
//
// Rotation (audit R8 PLT-15): a versioned box is "sb1", the 4-byte id of the key it was sealed
// for, then the anonymous box; boxes written before versions existed are the bare box. A
// PrivateKey can carry previous keys (WithPrevious, ParseKeyring) and opens boxes sealed for any
// of them, in either format. Readers must be deployed before writers emit the versioned format
// (WriteVersioned): an older reader cannot open it.
package sealedbox

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/nacl/box"
)

// PrivateKey opens boxes sealed for its public key, and for its previous keys.
type PrivateKey struct {
	private  [32]byte
	public   [32]byte
	previous []*PrivateKey
}

const magic = "sb1"

var (
	// ErrUnknownKey: the box names a key this service does not hold (rotated away, or sealed
	// for another service).
	ErrUnknownKey = errors.New("sealedbox: sealed for a key this service does not hold")
	// ErrCorrupt: the box does not open; for a box without a version this also covers a wrong key.
	ErrCorrupt = errors.New("sealedbox: cannot open: corrupted data or wrong key")
)

var writeVersioned atomic.Bool

// WriteVersioned makes Seal write versioned boxes. Turn it on only after every service and
// regional node that opens the boxes reads the versioned format.
func WriteVersioned(on bool) { writeVersioned.Store(on) }

// KeyID is the 4-byte id a versioned box names: the start of the SHA-256 of the public key.
func (k PublicKey) KeyID() []byte {
	sum := sha256.Sum256(k[:])
	return sum[:4]
}

// WithPrevious returns the key with older keys whose boxes it also opens. Seal still uses k.
func (k *PrivateKey) WithPrevious(previous ...*PrivateKey) *PrivateKey {
	out := &PrivateKey{private: k.private, public: k.public}
	out.previous = append(out.previous, previous...)
	return out
}

// ParseKeyring reads the current key and a comma-separated list of previous keys (as printed by
// Encode). Empty entries are ignored.
func ParseKeyring(current, previous string) (*PrivateKey, error) {
	key, err := ParsePrivateKey(current)
	if err != nil {
		return nil, err
	}
	var older []*PrivateKey
	for i, part := range strings.Split(previous, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, err := ParsePrivateKey(part)
		if err != nil {
			return nil, fmt.Errorf("previous key %d: %w", i+1, err)
		}
		if k.public == key.public {
			return nil, fmt.Errorf("previous key %d is the current key", i+1)
		}
		older = append(older, k)
	}
	return key.WithPrevious(older...), nil
}

// PublicKey seals boxes for one PrivateKey.
type PublicKey [32]byte

// GenerateKey returns a new key pair.
func GenerateKey() (*PrivateKey, error) {
	public, private, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &PrivateKey{private: *private, public: *public}, nil
}

// ParsePrivateKey reads a base64 private key (as printed by Encode).
func ParsePrivateKey(encoded string) (*PrivateKey, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) != 64 {
		return nil, errors.New("sealedbox: private key must be 64 bytes, base64")
	}
	var k PrivateKey
	copy(k.private[:], raw[:32])
	copy(k.public[:], raw[32:])
	var derived [32]byte
	curve25519.ScalarBaseMult(&derived, &k.private)
	if subtle.ConstantTimeCompare(derived[:], k.public[:]) != 1 {
		return nil, errors.New("sealedbox: private key public half does not match private half")
	}
	return &k, nil
}

// ParsePublicKey reads a base64 public key.
func ParsePublicKey(encoded string) (PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) != 32 {
		return PublicKey{}, errors.New("sealedbox: public key must be 32 bytes, base64")
	}
	var k PublicKey
	copy(k[:], raw)
	if k == (PublicKey{}) {
		return PublicKey{}, errors.New("sealedbox: public key is all zero")
	}
	return k, nil
}

func (k *PrivateKey) Encode() string {
	return base64.StdEncoding.EncodeToString(append(k.private[:], k.public[:]...))
}

func (k *PrivateKey) Public() PublicKey { return k.public }

func (k PublicKey) Encode() string { return base64.StdEncoding.EncodeToString(k[:]) }

// Seal encrypts plaintext for the holder of k's private key.
func (k PublicKey) Seal(plaintext []byte) ([]byte, error) {
	public := [32]byte(k)
	var out []byte
	if writeVersioned.Load() {
		out = append([]byte(magic), k.KeyID()...)
	}
	out, err := box.SealAnonymous(out, plaintext, &public, rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("sealedbox: seal: %w", err)
	}
	return out, nil
}

// Open decrypts a box sealed for k or one of its previous keys. A versioned box opens with the
// key it names; a box without a version is tried with every key. A legacy box can start with the
// version bytes by chance, so a versioned box that does not open is also tried as a legacy one.
func (k *PrivateKey) Open(sealed []byte) ([]byte, error) {
	keys := append([]*PrivateKey{k}, k.previous...)
	unknown := false
	if len(sealed) > len(magic)+4 && bytes.HasPrefix(sealed, []byte(magic)) {
		id, body := sealed[len(magic):len(magic)+4], sealed[len(magic)+4:]
		unknown = true
		for _, key := range keys {
			if bytes.Equal(key.Public().KeyID(), id) {
				unknown = false
				if out, ok := box.OpenAnonymous(nil, body, &key.public, &key.private); ok {
					return out, nil
				}
			}
		}
	}
	for _, key := range keys {
		if out, ok := box.OpenAnonymous(nil, sealed, &key.public, &key.private); ok {
			return out, nil
		}
	}
	if unknown {
		return nil, ErrUnknownKey
	}
	return nil, ErrCorrupt
}

// Publics are the public keys of this keyring: the current key first, then the previous ones.
func (k *PrivateKey) Publics() []PublicKey {
	out := []PublicKey{k.public}
	for _, p := range k.previous {
		out = append(out, p.public)
	}
	return out
}
