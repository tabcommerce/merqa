package storeexit

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/platform/sealedbox"
)

type restoreKeys struct {
	source *sealedbox.PrivateKey
	target sealedbox.PublicKey
}
type restoreKeyContext struct{}

func WithRestoreKeys(ctx context.Context, source *sealedbox.PrivateKey, target sealedbox.PublicKey) context.Context {
	return context.WithValue(ctx, restoreKeyContext{}, restoreKeys{source, target})
}
func (k restoreKeys) rewrap(box []byte) ([]byte, error) {
	plain, err := k.source.Open(box)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	if k.source.Public() == k.target {
		return box, nil
	}
	return k.target.Seal(plain)
}

// The previous S3 profile may contain credentials even when the current backend is local.
func (k restoreKeys) rekeyPrevious(ctx context.Context, q *exitrestore.Queries) error {
	var prev map[string]json.RawMessage
	previous, err := q.PreviousArchiveStorage(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(previous, &prev); err != nil {
		return err
	}
	raw := prev["sealed_credentials"]
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var encoded string
	if json.Unmarshal(raw, &encoded) != nil || !strings.HasPrefix(encoded, `\x`) {
		return ErrInvalidBundle
	}
	box, err := hex.DecodeString(encoded[2:])
	if err != nil {
		return ErrInvalidBundle
	}
	box, err = k.rewrap(box)
	if err != nil {
		return err
	}
	return q.ResealPreviousArchiveStorage(ctx, exitrestore.ResealPreviousArchiveStorageParams{Box: `\x` + hex.EncodeToString(box), KeyID: hex.EncodeToString(k.target.KeyID())})
}
