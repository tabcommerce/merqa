// Package command replays committed Admin creation results using the store's
// operation-keyed command receipts. The caller owns the business transaction.
package command

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type Receipt struct {
	Store     uuid.UUID
	Operation string
	Key       string
}

// Claim returns true after decoding an earlier successful result into out.
func (r Receipt) Claim(ctx context.Context, q *sqlc.Queries, input, out any) (bool, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return false, err
	}
	hash := sha256.Sum256(raw)
	n, err := q.ClaimCustomDataCommand(ctx, sqlc.ClaimCustomDataCommandParams{Operation: r.Operation, IdempotencyKey: r.Key, RequestDigest: hash[:]})
	if err != nil || n != 0 {
		return false, err
	}
	prior, err := q.ReadCustomDataResult(ctx, sqlc.ReadCustomDataResultParams{Operation: r.Operation, IdempotencyKey: r.Key})
	if err != nil {
		return false, err
	}
	if !bytes.Equal(prior.RequestDigest, hash[:]) {
		return false, &adminerr.ConflictError{}
	}
	return true, json.Unmarshal(prior.ResultJson, out)
}

func (r Receipt) Finish(ctx context.Context, q *sqlc.Queries, id, version int64, out any) error {
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	return q.FinishCustomDataCommand(ctx, sqlc.FinishCustomDataCommandParams{Operation: r.Operation, IdempotencyKey: r.Key, ResultID: id, ResultRevision: version, ResultJson: raw})
}

type requestKey struct{}

func WithKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, requestKey{}, key)
}
func Key(ctx context.Context) string { key, _ := ctx.Value(requestKey{}).(string); return key }
