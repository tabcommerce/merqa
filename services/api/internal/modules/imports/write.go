package imports

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// A new pairing of the same normalized source must still find its durable receipts after restore.
func sourceObjectKey(base, resource string, id int64) string {
	site := sha256.Sum256([]byte(base))
	return hex.EncodeToString(site[:]) + ":" + resource + ":" + strconv.FormatInt(id, 10)
}

// writeObject participates in the caller's page transaction. The session revision serializes
// writes with another page worker, source reconnection, cancellation and credential destruction.
func writeObject(ctx context.Context, tx pgx.Tx, session Session, resource, kind string, raw json.RawMessage, apply func(int64) (int64, error)) (int64, error) {
	id, ok := sourceID(raw)
	if !ok {
		return 0, sourceFailure(SourceInvalid)
	}
	q := sqlc.New(tx)
	if _, err := q.LockImportSessionPage(ctx, sqlc.LockImportSessionPageParams{RunID: session.ID, ExpectedRevision: session.Revision}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrSessionConflict
		}
		return 0, err
	}
	key := sourceObjectKey(session.SourceURL, resource, id)
	old, err := q.FindImportedObject(ctx, sqlc.FindImportedObjectParams{SourceKind: session.receiptKind(), SourceKey: key, TargetType: kind})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	sum := sha256.Sum256(raw)
	if bytes.Equal(sum[:], old.ContentDigest) {
		return old.TargetID, nil
	}
	target, err := apply(old.TargetID)
	if err != nil {
		return 0, err
	}
	if target <= 0 || old.TargetID != 0 && old.TargetID != target {
		return 0, errors.New("import target identity changed")
	}
	return target, q.SaveImportedObject(ctx, sqlc.SaveImportedObjectParams{SourceKind: session.receiptKind(), RunID: session.ID, SourceKey: key, TargetType: kind, TargetID: target, Digest: sum[:]})
}

func (s Session) receiptKind() string {
	if s.SourceKind == SourceShopify {
		return SourceShopify
	}
	return "woo"
}
