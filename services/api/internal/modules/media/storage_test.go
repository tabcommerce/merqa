package media

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestCredentialsSealedAndNoTxDuringProbe(t *testing.T) {
	db := pgtest.Pool(t)
	id := pgtest.Store(t, db)
	key, _ := sealedbox.GenerateKey()
	s := Storage{DB: db, Identity: id, Key: key.Public(), Enqueue: func(context.Context, pgx.Tx, assetstore.MediaCopyArgs) error { return nil }}
	config := assetstore.S3Config{Endpoint: "https://objects.example", Region: "us-east-1", Bucket: "media", PublicBase: "https://cdn.example", PathStyle: true}
	for _, mode := range []string{"write", "public", "leak", ""} {
		s.check = func(ctx context.Context, _ probeStore) error {
			if db.Stat().AcquiredConns() != 0 {
				t.Fatal("probe holds a database connection")
			}
			return probe(ctx, &probeBucket{mode: mode, keys: map[string][]byte{}})
		}
		out, err := s.Save(t.Context(), uuid.Nil, config, "secret-access", "secret-token")
		row, readErr := sqlc.New(db).MerchantMediaStorage(t.Context())
		if mode != "" {
			if err == nil || !errors.Is(readErr, pgx.ErrNoRows) {
				t.Fatal(mode, err, readErr)
			}
			continue
		}
		if err != nil || readErr != nil {
			t.Fatal(err, readErr)
		}
		data, _ := json.Marshal(out)
		if strings.Contains(string(data), "secret-") || strings.Contains(string(row.SealedCredentials), "secret-") {
			t.Fatal("credential disclosed")
		}
		plain, err := key.Open(row.SealedCredentials)
		if err != nil || string(plain) != `["secret-access","secret-token"]` {
			t.Fatal("cannot recover credentials")
		}
	}
}

func TestNativeUploadFencesStorageRevision(t *testing.T) {
	db := pgtest.Pool(t)
	q := sqlc.New(db)
	ctx := t.Context()
	rev := uuid.New()
	_, err := db.Exec(ctx, `INSERT INTO media_storage_settings(revision,backend,endpoint,region,bucket,public_base_url,path_style,sealed_credentials,sealing_key_id,state,copy_cursor) VALUES($1,'s3','https://s3.example','auto','media','https://cdn.example',true,'sealed','id','copying','z')`, rev)
	if err != nil {
		t.Fatal(err)
	}
	p := sqlc.InsertNativeMediaParams{Filename: "f", StorageKey: "a", Intent: "upload-1"}
	if _, err = q.InsertNativeMedia(ctx, p); err != nil {
		t.Fatal(err)
	}
	row, err := q.MerchantMediaStorage(ctx)
	if err != nil || row.CopyEpoch != 1 || row.CopyCursor != "" {
		t.Fatal(err, row.CopyEpoch, row.CopyCursor)
	}
	_, err = db.Exec(ctx, `UPDATE media_storage_settings SET state='active'`)
	if err != nil {
		t.Fatal(err)
	}
	p.Intent = "upload-2"
	if _, err = q.InsertNativeMedia(ctx, p); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("obsolete backend published", err)
	}
	p.StorageRevision = rev
	if _, err = q.InsertNativeMedia(ctx, p); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreDefaultStagesPreviousCredentialsOnly(t *testing.T) {
	db := pgtest.Pool(t)
	id := pgtest.Store(t, db)
	key, _ := sealedbox.GenerateKey()
	s := Storage{DB: db, Identity: id, Key: key.Public(), Enqueue: func(context.Context, pgx.Tx, assetstore.MediaCopyArgs) error { return nil }, check: func(context.Context, probeStore) error { return nil }}
	config := assetstore.S3Config{Endpoint: "https://objects.example", Region: "us-east-1", Bucket: "media", PublicBase: "https://cdn.example", PathStyle: true}
	staged, err := s.Save(t.Context(), uuid.Nil, config, "signer", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(t.Context(), "UPDATE media_storage_settings SET state='active'"); err != nil {
		t.Fatal(err)
	}
	defaultStorage := &Library{Root: t.TempDir(), PublicBase: "https://original.example"}
	pending, err := s.RestoreDefault(t.Context(), staged.Revision, defaultStorage)
	if err != nil {
		t.Fatal(err)
	}
	active, revision, err := s.Resolve(t.Context(), key)
	if err != nil || active == nil || revision != staged.Revision || pending.State != "copying" {
		t.Fatal("lost old backend during copy", err)
	}
	row, err := sqlc.New(db).MerchantMediaStorage(t.Context())
	if err != nil || row.SealedCredentials != nil || row.Backend != "local" || len(row.Previous) == 0 {
		t.Fatal("unexpected fallback settings", err)
	}
}
