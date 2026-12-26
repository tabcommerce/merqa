package mediacopy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

type testBucket map[string][]byte

func (b testBucket) Open(_ context.Context, k string) (io.ReadCloser, int64, error) {
	v, ok := b[k]
	if !ok {
		return nil, 0, errors.New("missing object")
	}
	return io.NopCloser(bytes.NewReader(v)), int64(len(v)), nil
}
func (b testBucket) Put(_ context.Context, k string, v []byte, _ string) error {
	b[k] = bytes.Clone(v)
	return nil
}
func fixture(t *testing.T) (Worker, uuid.UUID, testBucket, testBucket) {
	db := pgtest.Pool(t)
	id := pgtest.Store(t, db)
	revision := uuid.New()
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO media_storage_settings(revision,backend,endpoint,region,bucket,public_base_url,path_style,sealed_credentials,sealing_key_id,state) VALUES($1,'s3','https://objects.example','auto','media','https://cdn.example',true,'test','test','copying')`, revision)
	if err != nil {
		t.Fatal(err)
	}
	src, dst := testBucket{}, testBucket{}
	for _, name := range []string{"one", "two"} {
		data := []byte(name)
		sha := sha256.Sum256(data)
		k := fmt.Sprintf("media/%s/%x/%s", id, sha, name)
		src[k] = data
		_, err = db.Exec(ctx, `INSERT INTO commerce.media_files(storage_key,sha256,size_bytes,mime_type,url) VALUES($1,$2,$3,'image/png','original')`, k, sha[:], len(data))
		if err != nil {
			t.Fatal(err)
		}
	}
	return Worker{DB: db, Identity: id, stores: func(sqlc.MediaStorageSetting) (reader, bucket, error) { return src, dst, nil }}, revision, src, dst
}
func TestCopyResumesAndSwitchesAtomically(t *testing.T) {
	w, rev, _, dst := fixture(t)
	ctx := t.Context()
	if _, err := w.DB.Exec(ctx, `UPDATE commerce.media_files SET alt_text='cotton';
 INSERT INTO commerce.products(title,slug,status,product_kind) VALUES ('Photo','photo','active','simple');
 INSERT INTO commerce.product_media SELECT p.id,f.id,1 FROM commerce.products p,commerce.media_files f ORDER BY f.id LIMIT 1`); err != nil {
		t.Fatal(err)
	}
	if done, err := w.step(ctx, rev, false); err != nil || done || len(dst) != 1 {
		t.Fatal(done, err, len(dst))
	}
	var cursor string
	if err := w.DB.QueryRow(ctx, `SELECT copy_cursor FROM media_storage_settings WHERE state='copying'`).Scan(&cursor); err != nil || cursor == "" {
		t.Fatal(err)
	}
	restarted := Worker{DB: w.DB, Identity: w.Identity, stores: w.stores}
	for range 4 {
		done, err := restarted.step(ctx, rev, false)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
	}
	var current bool
	if err := w.DB.QueryRow(ctx, `SELECT commerce.product_images(p.id)->0->>'src'=f.url AND commerce.product_images(p.id)->0->>'alt'='cotton' FROM commerce.products p JOIN commerce.media_files f ON f.id::text=commerce.product_images(p.id)->0->>'id'`).Scan(&current); err != nil || !current {
		t.Fatal("product image still uses previous origin", err)
	}
	var published bool
	if err := w.DB.QueryRow(ctx, `SELECT state='active' AND (SELECT bool_and(url LIKE 'https://cdn.example/media/%') FROM commerce.media_files) FROM media_storage_settings`).Scan(&published); err != nil || !published || len(dst) != 2 {
		t.Fatal(err, published, len(dst))
	}
}
func TestCopyFailureKeepsOriginalStorage(t *testing.T) {
	w, rev, src, _ := fixture(t)
	clear(src)
	if _, err := w.step(t.Context(), rev, true); err == nil {
		t.Fatal("missing source accepted")
	}
	var kept bool
	if err := w.DB.QueryRow(t.Context(), `SELECT state='failed' AND (SELECT bool_and(url='original') FROM commerce.media_files) FROM media_storage_settings`).Scan(&kept); err != nil || !kept {
		t.Fatal(err, kept)
	}
}
