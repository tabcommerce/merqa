package storeexit

import (
	"context"
	"encoding/hex"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/platform/sealedbox"
)

type klaviyoArchiveRow struct {
	Key      []byte    `json:"sealed_api_key"`
	List     string    `json:"list_id"`
	Account  string    `json:"account_name"`
	Enabled  bool      `json:"enabled"`
	Verified time.Time `json:"verified_at"`
}

func (r klaviyoArchiveRow) reseal(ctx context.Context) (exitrestore.RestoreKlaviyoSettingsParams, error) {
	var zero exitrestore.RestoreKlaviyoSettingsParams
	key, err := sealedbox.ParsePrivateKey(os.Getenv("SEALING_KEY"))
	if keys, ok := ctx.Value(restoreKeyContext{}).(restoreKeys); ok {
		key = keys.source
		err = nil
	}
	if err != nil {
		return zero, err
	}
	cipher := r.Key
	plain, err := key.Open(cipher)
	if err != nil {
		ring, err := sealedbox.ParseKeyring(os.Getenv("SEALING_KEY"), os.Getenv("SEALING_KEY_PREVIOUS"))
		if err != nil {
			return zero, err
		}
		plain, err = ring.Open(cipher)
		if err != nil {
			return zero, err
		}
		defer clear(plain)
		cipher, err = key.Public().Seal(plain)
		if err != nil {
			return zero, err
		}
	} else {
		clear(plain)
	}
	return exitrestore.RestoreKlaviyoSettingsParams{SealedApiKey: cipher, SealingKeyID: hex.EncodeToString(key.Public().KeyID()), Enabled: r.Enabled, List: r.List, AccountName: r.Account, VerifiedAt: pgtype.Timestamptz{Time: r.Verified, Valid: true}}, nil
}
