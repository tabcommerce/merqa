package sealedbox

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
)

// AppIdentityKeys derives a distinct signing key for each shop and issuer.
// The deployment keyring is persistent across replicas. Only the current
// signing key is returned. Previous secrets contribute verification keys only.
func (k *PrivateKey) AppIdentityKeys(store [16]byte, issuer string) (ed25519.PrivateKey, []ed25519.PublicKey, error) {
	if k == nil || k.private == [32]byte{} || store == [16]byte{} || issuer == "" {
		return nil, nil, errors.New("app identity key unavailable")
	}
	var signing ed25519.PrivateKey
	var public []ed25519.PublicKey
	for _, key := range append([]*PrivateKey{k}, k.previous...) {
		seed, err := hkdf.Key(sha256.New, key.private[:], store[:], "merqa/app-id-token/ed25519/v1\x00"+issuer, ed25519.SeedSize)
		if err != nil {
			return nil, nil, err
		}
		priv := ed25519.NewKeyFromSeed(seed)
		if signing == nil {
			signing = priv
		}
		public = append(public, priv.Public().(ed25519.PublicKey))
	}
	return signing, public, nil
}
