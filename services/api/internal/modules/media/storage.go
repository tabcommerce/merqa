package media

import (
	"context"
	"encoding/hex"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/platform/storeidentity"
)

// Identity is the verified startup identity. Enqueue inserts the copy job in the settings transaction.
type Storage struct {
	DB       postgres.DB
	Identity uuid.UUID
	Key      sealedbox.PublicKey
	Enqueue  func(context.Context, pgx.Tx, assetstore.MediaCopyArgs) error
	check    func(context.Context, probeStore) error
}
type StorageView struct {
	Scanned, Queued int64
	assetstore.S3Config
	Revision uuid.UUID `json:"revision"`
	State    string    `json:"state"`
	Backend  string    `json:"backend"`
}

func (s Storage) Get(ctx context.Context) (StorageView, error) {
	row, err := sqlc.New(s.DB).MerchantMediaStorage(ctx)
	if err != nil {
		return StorageView{}, err
	}
	progress, err := sqlc.New(s.DB).MerchantMediaCopyProgress(ctx, row.CopyCursor)
	if err != nil {
		return StorageView{}, err
	}
	return StorageView{Scanned: progress.Scanned, Queued: progress.Queued, S3Config: assetstore.S3Config{Endpoint: row.Endpoint, Region: row.Region, Bucket: row.Bucket, PublicBase: row.PublicBaseUrl, PathStyle: row.PathStyle}, Revision: row.Revision, State: row.State, Backend: row.Backend}, nil
}

func (l *Library) Storage(ctx context.Context, expected uuid.UUID) (Storage, error) {
	if l.Key == nil {
		return Storage{}, errors.New("media sealing key unavailable")
	}
	id, err := storeidentity.Load(ctx, l.DB, expected.String())
	if err != nil {
		return Storage{}, err
	}
	return Storage{DB: l.DB, Identity: id, Key: l.Key.Public(), check: l.checkStorage, Enqueue: func(ctx context.Context, tx pgx.Tx, args assetstore.MediaCopyArgs) error {
		client, err := riverqueue.New(l.DB, &river.Config{})
		if err != nil {
			return err
		}
		_, err = client.InsertTx(ctx, tx, args, nil)
		return err
	}}, nil
}

func (s Storage) Test(ctx context.Context, c assetstore.S3Config, access, secret string) error {
	target, err := assetstore.NewMerchantS3(s.Identity, c, access, secret)
	if err != nil {
		return &adminerr.Error{Status: 422, Code: "media_mode_unavailable", Message: "Invalid S3 configuration."}
	}
	check := s.check
	if check == nil {
		check = probe
	}
	return check(ctx, target)
}

func (s Storage) Save(ctx context.Context, expected uuid.UUID, c assetstore.S3Config, access, secret string) (StorageView, error) {
	if s.Enqueue == nil {
		return StorageView{}, errors.New("media copy scheduler unavailable")
	}
	if err := s.Test(ctx, c, access, secret); err != nil {
		return StorageView{}, err
	}
	sealed, err := assetstore.SealS3Credentials(s.Key, access, secret)
	if err != nil {
		return StorageView{}, err
	}
	return s.stage(ctx, expected, "s3", c, sealed, hex.EncodeToString(s.Key.KeyID()))
}
func (s Storage) RestoreDefault(ctx context.Context, expected uuid.UUID, l *Library) (StorageView, error) {
	backend := "local"
	if l.Objects != nil {
		backend = "r2"
	}
	return s.stage(ctx, expected, backend, assetstore.S3Config{PublicBase: l.PublicBase, PathStyle: true}, nil, "")
}
func (s Storage) stage(ctx context.Context, expected uuid.UUID, backend string, c assetstore.S3Config, sealed []byte, keyID string) (StorageView, error) {
	revision := uuid.New()
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := sqlc.New(tx).FenceFirstMediaCopy(ctx); err != nil {
			return err
		}
		n, err := sqlc.New(tx).StageMerchantMediaStorage(ctx, sqlc.StageMerchantMediaStorageParams{Backend: backend, Revision: revision, Expected: expected, Endpoint: c.Endpoint, Region: c.Region, Bucket: c.Bucket, PublicBaseUrl: c.PublicBase, PathStyle: c.PathStyle, SealedCredentials: sealed, SealingKeyID: keyID})
		if err != nil {
			return err
		}
		if n != 1 {
			return &adminerr.ConflictError{}
		}
		return s.Enqueue(ctx, tx, assetstore.MediaCopyArgs{Revision: revision})
	})
	if err != nil {
		return StorageView{}, err
	}
	return StorageView{S3Config: c, Revision: revision, State: "copying", Backend: backend}, nil
}

// Resolve returns the current writer and its database fence. A nil writer uses the startup backend.
func (s Storage) Resolve(ctx context.Context, key *sealedbox.PrivateKey) (*assetstore.MerchantS3, uuid.UUID, error) {
	row, err := sqlc.New(s.DB).MerchantMediaStorage(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, uuid.Nil, nil
	}
	if err != nil {
		return nil, uuid.Nil, err
	}
	if _, err = storeidentity.Load(ctx, s.DB, s.Identity.String()); err != nil {
		return nil, uuid.Nil, err
	}
	if row.State != "active" {
		return assetstore.PreviousMediaStorage(s.Identity, row.Previous, key)
	}
	if row.Backend != "s3" {
		return nil, row.Revision, nil
	}
	writer, err := assetstore.OpenMerchantS3(s.Identity, assetstore.S3Config{Endpoint: row.Endpoint, Region: row.Region, Bucket: row.Bucket, PublicBase: row.PublicBaseUrl, PathStyle: row.PathStyle}, key, row.SealedCredentials)
	return writer, row.Revision, err
}
