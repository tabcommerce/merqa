package assetstore

import (
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"tabcommerce.io/platform/sealedbox"
)

// Only the ciphertext and sealing key ID are persisted.
func SealS3Credentials(key sealedbox.PublicKey, access, secret string) ([]byte, error) {
	if key == (sealedbox.PublicKey{}) || access == "" || secret == "" {
		return nil, errors.New("missing S3 credentials or sealing key")
	}
	data, err := json.Marshal([2]string{access, secret})
	if err != nil {
		return nil, err
	}
	return key.Seal(data)
}
func OpenMerchantS3(id uuid.UUID, config S3Config, key *sealedbox.PrivateKey, sealed []byte) (*MerchantS3, error) {
	if key == nil {
		return nil, errors.New("missing S3 sealing key")
	}
	data, err := key.Open(sealed)
	if err != nil {
		return nil, err
	}
	var creds [2]string
	if err = json.Unmarshal(data, &creds); err != nil {
		return nil, errors.New("invalid sealed S3 credentials")
	}
	return NewMerchantS3(id, config, creds[0], creds[1])
}

type MediaCopyArgs struct {
	Revision uuid.UUID `json:"revision"`
}

func (MediaCopyArgs) Kind() string { return "media_storage_copy" }

func (MediaCopyArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: "periodic", MaxAttempts: 5, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}
