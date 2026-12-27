// Package media manages merchant media storage and metadata.
package media

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/fsync"
	"tabcommerce.io/platform/sealedbox"
)

// One library is shared by the admin file editor and all resource pickers.
type Library struct {
	ResolveThemeImages func(context.Context) error
	DB                 *pgxpool.Pool
	Key                *sealedbox.PrivateKey
	Root               string // isolated media directory; storage keys include its media/ prefix
	Objects            *assetstore.R2
	PublicBase         string
	checkStorage       func(context.Context, probeStore) error
}

const MaxLibraryBytes = 20 << 20

type FileBlob struct {
	Body          []byte
	Width, Height int32
}

func (l *Library) storeBlob(ctx context.Context, store uuid.UUID, filename, mime, intent string, blob FileBlob) (int64, error) {
	if store == uuid.Nil || filename == "." || filename == ".." || filename == "" || len(filename) > 255 || strings.ContainsAny(filename, "/\\\x00\r\n") || (l.Root == "" && l.Objects == nil) {
		return 0, &adminerr.Error{Status: 422, Message: "Invalid media filename or store."}
	}
	if len(blob.Body) == 0 || len(blob.Body) > MaxLibraryBytes {
		return 0, &adminerr.Error{Status: 422, Message: "Invalid file size."}
	}
	target, revision, err := (Storage{DB: l.DB, Identity: store}).Resolve(ctx, l.Key)
	if err != nil {
		return 0, err
	}
	digest := sha256.Sum256(blob.Body)
	hash := hex.EncodeToString(digest[:])
	objectName := filename
	if (target != nil || l.Objects != nil) && (!safeObjectName.MatchString(filename) || strings.HasPrefix(filename, "encoded-")) {
		objectName = "encoded-" + base64.RawURLEncoding.EncodeToString([]byte(filename))
	}
	storageKey := path.Join("media", store.String(), hash, objectName)
	href := strings.TrimRight(l.PublicBase, "/") + "/media/" + hash + "/" + url.PathEscape(filename)
	if target != nil {
		href, err = target.PublicURL(storageKey)
		if err != nil {
			return 0, err
		}
	} else if l.Objects != nil {
		href = strings.TrimRight(l.PublicBase, "/") + "/" + storageKey
	}
	preview := ""
	if strings.HasPrefix(mime, "image/") {
		preview = href
	}

	q := sqlc.New(l.DB)
	generation := uuid.New()
	if err = l.reserve(ctx, q, storageKey, revision, target, generation, "upload"); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if target != nil {
		err = target.Put(ctx, storageKey, blob.Body, mime)
	} else if l.Objects != nil {
		disposition := "inline"
		if mime == "application/pdf" {
			disposition = "attachment"
		}
		err = l.Objects.PutImmutable(ctx, storageKey, blob.Body, mime, disposition)
	} else {
		err = l.writeLocal(store, hash, filename, blob)
	}
	if err != nil {
		return 0, err
	}
	// Publish metadata and release the upload reservation atomically. A
	// timed-out upload can never rebind a key reclaimed by a new operation.
	var id int64
	err = pgx.BeginFunc(ctx, l.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := finishOperation(ctx, q, generation, generation); err != nil {
			return err
		}
		var e error
		id, e = q.InsertNativeMedia(ctx, sqlc.InsertNativeMediaParams{StorageRevision: revision, Name: strings.TrimSuffix(filename, path.Ext(filename)), Filename: filename, MimeType: mime, StorageKey: storageKey, Url: href, PreviewUrl: preview, SizeBytes: int64(len(blob.Body)), Sha: digest[:], Width: blob.Width, Height: blob.Height, Intent: intent})
		return e
	})
	if err != nil {
		// A lost COMMIT response might already have published this upload.
		// Make its durable reservation eligible for a fresh reference check.
		_ = q.FailMediaCleanup(context.WithoutCancel(ctx), sqlc.FailMediaCleanupParams{Generation: generation, Lease: generation})
		if cleanErr := l.cleanup(context.WithoutCancel(ctx), store, generation, true); cleanErr != nil {
			return 0, errors.Join(err, cleanErr)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, &adminerr.Error{Status: 409, Code: "merqa_idempotency_conflict", Message: "Upload key belongs to a different file."}
		}
	}
	return id, err
}

var safeObjectName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func (l *Library) writeLocal(store uuid.UUID, hash, filename string, blob FileBlob) error {
	dir := filepath.Join(l.Root, store.String(), hash)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(blob.Body); err == nil {
		err = fsync.File(f)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), filepath.Join(dir, filename)); err != nil {
		return err
	}
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer directory.Close()
	return fsync.File(directory)
}
func (l *Library) Delete(ctx context.Context, store uuid.UUID, id int64, version string) error {
	rev, err := strconv.ParseInt(version, 10, 64)
	if err != nil {
		return &adminerr.ConflictError{}
	}
	if l.ResolveThemeImages != nil {
		if err := l.ResolveThemeImages(ctx); err != nil {
			return &adminerr.Error{Status: 409, Code: "media_references_unverified", Message: "Theme image references could not be verified. Retry after confirming theme storage."}
		}
	}
	var generation uuid.UUID
	err = pgx.BeginFunc(ctx, l.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		r := command.Receipt{Store: store, Operation: "admin.media.delete", Key: fmt.Sprintf("%d:%d", id, rev)}
		seen, err := r.Claim(ctx, q, id, &generation)
		if seen || err != nil {
			return err
		}
		// DELETE locks the file. The resource and document foreign keys also
		// protect references hidden from the current Admin user.
		key, err := q.DeleteMediaMetadata(ctx, sqlc.DeleteMediaMetadataParams{FileID: id, ExpectedVersion: rev})
		if errors.Is(err, pgx.ErrNoRows) {
			return &adminerr.ConflictError{}
		}
		if err != nil {
			return err
		}
		if key != "" {
			target, revision, e := (Storage{DB: tx, Identity: store}).Resolve(ctx, l.Key)
			if e != nil {
				return e
			}
			generation = uuid.New()
			if e = l.reserve(ctx, q, key, revision, target, generation, "delete"); e != nil {
				return e
			}
		}
		return r.Finish(ctx, q, id, rev, generation)
	})
	var conflict *pgconn.PgError
	if errors.As(err, &conflict) && (conflict.Code == "23503" || conflict.Code == "23001") {
		return &adminerr.Error{Status: 409, Code: "media_in_use", Message: "Remove all file references before deleting this file."}
	}
	if err != nil || generation == uuid.Nil {
		return err
	}
	return l.cleanup(ctx, store, generation, true)
}

func (l *Library) unlinkUnused(ctx context.Context, store uuid.UUID, key string, target *assetstore.MerchantS3) error {
	prefix := "media/" + store.String() + "/"
	rel, ok := strings.CutPrefix(key, prefix)
	if !ok || !filepath.IsLocal(rel) || path.Clean(rel) != rel {
		return fmt.Errorf("invalid stored media key")
	}
	used, err := sqlc.New(l.DB).MediaStorageReferenced(ctx, key)
	if err != nil || used {
		return err
	}
	if target != nil {
		return target.Delete(ctx, key)
	}
	if l.Objects != nil {
		return l.Objects.Delete(ctx, key)
	}
	if l.Root == "" {
		return errors.New("local media storage unavailable")
	}
	err = os.Remove(filepath.Join(l.Root, store.String(), rel))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
