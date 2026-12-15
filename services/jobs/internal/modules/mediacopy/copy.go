// Package mediacopy transfers verified native library objects before publishing a merchant S3 configuration.
package mediacopy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/fsync"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/platform/storeidentity"
)

type reader interface {
	Open(context.Context, string) (io.ReadCloser, int64, error)
}
type bucket interface {
	reader
	Put(context.Context, string, []byte, string) error
}

type Worker struct {
	river.WorkerDefaults[assetstore.MediaCopyArgs]
	DB       *pgxpool.Pool
	Identity uuid.UUID
	Key      *sealedbox.PrivateKey
	Root     string
	R2       *assetstore.R2
	stores   func(sqlc.MediaStorageSetting) (reader, bucket, error)
}

func (w *Worker) Work(ctx context.Context, job *river.Job[assetstore.MediaCopyArgs]) error {
	id, err := storeidentity.Load(ctx, w.DB, os.Getenv("MERQA_STORE_ID"))
	if err != nil {
		return err
	}
	instance := *w
	instance.Identity = id
	last := job.Attempt >= job.MaxAttempts
	until := time.Now().Add(20 * time.Second)
	for range 32 {
		var done bool
		done, err = instance.step(ctx, job.Args.Revision, last)
		if err != nil {
			break
		}
		if done {
			return nil
		}
		if time.Now().After(until) {
			break
		}
	}
	if err != nil {
		if last && ctx.Err() == nil {
			// A concurrent upload can invalidate the checkpoint before a final failure
			// is recorded. Keep the durable job alive until a terminal state commits.
			_, pendingErr := sqlc.New(w.DB).CopyingMediaStorage(ctx, job.Args.Revision)
			if !errors.Is(pendingErr, pgx.ErrNoRows) {
				return river.JobSnooze(10 * time.Second)
			}
		}
		return err
	}
	return river.JobSnooze(time.Second)
}
func (w *Worker) step(ctx context.Context, revision uuid.UUID, last bool) (finished bool, stepErr error) {
	q := sqlc.New(w.DB)
	s, err := q.CopyingMediaStorage(ctx, revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	defer func() {
		if stepErr != nil && last && ctx.Err() == nil {
			_, markErr := q.FailMediaCopy(ctx, sqlc.FailMediaCopyParams{Revision: revision, CursorKey: s.CopyCursor, Epoch: s.CopyEpoch})
			stepErr = errors.Join(stepErr, markErr)
		}
	}()
	f, err := q.NextMediaCopy(ctx, s.CopyCursor)
	if errors.Is(err, pgx.ErrNoRows) {
		var done bool
		err = pgx.BeginFunc(ctx, w.DB, func(tx pgx.Tx) error {
			tq := sqlc.New(tx)
			n, err := tq.ActivateMediaCopy(ctx, sqlc.ActivateMediaCopyParams{Revision: revision, CursorKey: s.CopyCursor, Epoch: s.CopyEpoch})
			if err != nil || n == 0 {
				return err
			}
			done = true
			return tq.PublishMerchantMediaURLs(ctx, sqlc.PublishMerchantMediaURLsParams{BaseUrl: strings.TrimRight(s.PublicBaseUrl, "/"), LocalVolume: s.Backend == "local"})
		})
		return done, err
	}
	if err != nil {
		return false, err
	}
	stores := w.stores
	if stores == nil {
		stores = w.backends
	}
	src, dst, err := stores(s)
	if err == nil {
		err = copyVerified(ctx, w.Identity, src, dst, f)
	}
	if err != nil {

		return false, err
	}
	_, err = q.AdvanceMediaCopy(ctx, sqlc.AdvanceMediaCopyParams{Revision: revision, CursorKey: s.CopyCursor, NextKey: f.StorageKey, Epoch: s.CopyEpoch})
	return false, err
}
func (w *Worker) backends(s sqlc.MediaStorageSetting) (reader, bucket, error) {
	c := assetstore.S3Config{Endpoint: s.Endpoint, Region: s.Region, Bucket: s.Bucket, PublicBase: s.PublicBaseUrl, PathStyle: s.PathStyle}
	var startup bucket = localMedia(w.Root)
	if w.R2 != nil {
		startup = nativeR2{w.R2}
	}
	var dst bucket = startup
	if s.Backend == "s3" {
		merchant, err := assetstore.OpenMerchantS3(w.Identity, c, w.Key, s.SealedCredentials)
		if err != nil {
			return nil, nil, err
		}
		dst = merchant
	}
	prev, _, err := assetstore.PreviousMediaStorage(w.Identity, s.Previous, w.Key)
	if err != nil {
		return nil, nil, err
	}
	if prev != nil {
		return prev, dst, nil
	}
	return startup, dst, nil
}

type nativeR2 struct{ *assetstore.R2 }

func (r nativeR2) Put(ctx context.Context, key string, body []byte, mime string) error {
	disposition := "inline"
	if mime == "application/pdf" {
		disposition = "attachment"
	}
	return r.PutImmutable(ctx, key, body, mime, disposition)
}

type localMedia string

func (l localMedia) Put(_ context.Context, key string, body []byte, _ string) error {
	if string(l) == "" {
		return errors.New("media directory unavailable")
	}
	if err := os.MkdirAll(string(l), 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(string(l))
	if err != nil {
		return err
	}
	defer root.Close()
	rel := strings.TrimPrefix(key, "media/")
	dir := path.Dir(rel)
	if err = root.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".merqa-copy-"+uuid.NewString())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(body)
	if err == nil {
		err = fsync.File(f)
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if err = root.Rename(tmp, rel); err != nil {
		return err
	}
	directory, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer directory.Close()
	return fsync.File(directory)
}
func (l localMedia) Open(_ context.Context, key string) (io.ReadCloser, int64, error) {
	root, err := os.OpenRoot(string(l))
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	f, err := root.Open(strings.TrimPrefix(key, "media/"))
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, st.Size(), nil
}
func copyVerified(ctx context.Context, id uuid.UUID, src reader, dst bucket, f sqlc.NextMediaCopyRow) error {
	prefix := "media/" + id.String() + "/" + hex.EncodeToString(f.Sha256) + "/"
	name, ok := strings.CutPrefix(f.StorageKey, prefix)
	if !ok || len(f.Sha256) != sha256.Size || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || f.SizeBytes < 1 || f.SizeBytes > 20<<20 {
		return errors.New("invalid library object metadata")
	}
	data, err := verifiedRead(ctx, src, f)
	if err != nil {
		return err
	}
	if err = dst.Put(ctx, f.StorageKey, data, f.MimeType); err != nil {
		return err
	}
	_, err = verifiedRead(ctx, dst, f)
	return err
}
func verifiedRead(ctx context.Context, source reader, f sqlc.NextMediaCopyRow) ([]byte, error) {
	r, n, err := source.Open(ctx, f.StorageKey)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if n >= 0 && n != f.SizeBytes {
		return nil, errors.New("library object length mismatch")
	}
	data, err := io.ReadAll(io.LimitReader(r, f.SizeBytes+1))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != f.SizeBytes || !bytes.Equal(sum[:], f.Sha256) {
		return nil, errors.New("library object digest mismatch")
	}
	return data, nil
}
