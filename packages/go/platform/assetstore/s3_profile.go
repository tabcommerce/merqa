package assetstore

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"tabcommerce.io/platform/sealedbox"
)

// PreviousMediaStorage resolves the last active merchant configuration preserved by the staging transaction.
// A nil result selects the deployment's original local/R2 backend.
func PreviousMediaStorage(id uuid.UUID, raw []byte, key *sealedbox.PrivateKey) (*MerchantS3, uuid.UUID, error) {
	if len(raw) == 0 {
		return nil, uuid.Nil, nil
	}
	var p struct {
		Revision                 uuid.UUID
		Backend                  string
		Endpoint, Region, Bucket string
		PublicBase               string `json:"public_base_url"`
		PathStyle                bool   `json:"path_style"`
		Sealed                   string `json:"sealed_credentials"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, uuid.Nil, err
	}
	if (p.Backend == "local" || p.Backend == "r2") && p.Revision != uuid.Nil {
		return nil, p.Revision, nil
	}
	if p.Backend != "s3" || p.Revision == uuid.Nil {
		return nil, uuid.Nil, errors.New("invalid previous merchant storage configuration")
	}
	data, err := hex.DecodeString(strings.TrimPrefix(p.Sealed, `\x`))
	if err != nil {
		return nil, uuid.Nil, err
	}
	s, err := OpenMerchantS3(id, S3Config{Endpoint: p.Endpoint, Region: p.Region, Bucket: p.Bucket, PublicBase: p.PublicBase, PathStyle: p.PathStyle}, key, data)
	return s, p.Revision, err
}
func (s *MerchantS3) PublicURL(key string) (string, error) {
	url, err := s.objectURL(key)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(s.config.PublicBase, "/") + strings.TrimPrefix(url, s.origin), nil
}
