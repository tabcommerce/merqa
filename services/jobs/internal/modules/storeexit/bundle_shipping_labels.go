package storeexit

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/sealedbox"
	labels "tabcommerce.io/platform/shippinglabels"
)

func writeShippingConnections(ctx context.Context, q *sqlc.Queries, _ uuid.UUID, _ time.Time, w io.Writer) (int64, error) {
	rows, err := q.ExportLabelConnections(ctx)
	if err != nil {
		return 0, err
	}
	pending := make([]archivedConnection, 0, len(rows))
	for _, raw := range rows {
		var r archivedConnection
		if err := json.Unmarshal(raw, &r); err != nil {
			return 0, err
		}
		pending = append(pending, r)
	}
	return writeRows(w, func() ([]archivedConnection, error) { page := pending; pending = nil; return page, nil })
}

// WithShippingReseal supplies the offline restore's source keyring and target public key.
// A restore retaining the source sealing key preserves the original ciphertext and key ID.
type shippingReseal struct {
	source *sealedbox.PrivateKey
	target sealedbox.PublicKey
}

type shippingResealKey struct{}

func WithShippingReseal(ctx context.Context, source *sealedbox.PrivateKey, target sealedbox.PublicKey) context.Context {
	return context.WithValue(ctx, shippingResealKey{}, shippingReseal{source, target})
}

type archivedConnection struct {
	Provider string          `json:"provider"`
	Sealed   string          `json:"sealed_credentials"`
	KeyID    string          `json:"sealing_key_id"`
	Verified time.Time       `json:"verified_at"`
	Settings json.RawMessage `json:"settings"`
}

func restoreShippingConnections(ctx context.Context, q *exitrestore.Queries, _ uuid.UUID, _ time.Time, r io.Reader, n int64) error {
	return restoreRows(r, n, func(row archivedConnection) bool {
		return len(row.Sealed) > 2 && strings.HasPrefix(row.Sealed, `\x`) && row.KeyID != ""
	}, func(batch []byte, _ int) error {
		keys, rewrap := ctx.Value(shippingResealKey{}).(shippingReseal)
		if rewrap {
			var rows []archivedConnection
			if err := json.Unmarshal(batch, &rows); err != nil {
				return err
			}
			for i, row := range rows {
				box, err := hex.DecodeString(row.Sealed[2:])
				if err != nil {
					return err
				}
				c, err := labels.OpenCredential(keys.source, row.Provider, box)
				if err != nil {
					return err
				}
				raw, err := json.Marshal(c)
				if err != nil {
					return err
				}
				box, err = keys.target.Seal(raw)
				if err != nil {
					return err
				}
				rows[i].KeyID = hex.EncodeToString(keys.target.KeyID())
				rows[i].Sealed = `\x` + hex.EncodeToString(box)
			}
			var err error
			batch, err = json.Marshal(rows)
			if err != nil {
				return err
			}
		}
		return q.RestoreLabelConnections(ctx, batch)
	})
}
