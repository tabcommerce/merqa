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
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
	DB           *pgxpool.Pool
	Key          *sealedbox.PrivateKey
	Root         string // isolated media directory; storage keys include its media/ prefix
	Objects      *assetstore.R2
	PublicBase   string
	checkStorage func(context.Context, probeStore) error
	writes       sync.Mutex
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

	l.writes.Lock()
	defer l.writes.Unlock()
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
	q := sqlc.New(l.DB)
	id, err := q.InsertNativeMedia(ctx, sqlc.InsertNativeMediaParams{StorageRevision: revision, Name: strings.TrimSuffix(filename, path.Ext(filename)), Filename: filename, MimeType: mime, StorageKey: storageKey, Url: href, PreviewUrl: preview, SizeBytes: int64(len(blob.Body)), Sha: digest[:], Width: blob.Width, Height: blob.Height, Intent: intent})
	if err != nil {
		if cleanErr := l.unlinkUnused(context.WithoutCancel(ctx), store, storageKey, target); cleanErr != nil {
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
	l.writes.Lock()
	defer l.writes.Unlock()
	// Keep the immutable key after deleting the catalog row so a failed unlink
	// can be retried without holding a database transaction during remote I/O.
	var key string
	err = pgx.BeginFunc(ctx, l.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		r := command.Receipt{Store: store, Operation: "admin.media.delete", Key: fmt.Sprintf("%d:%d", id, rev)}
		seen, err := r.Claim(ctx, q, id, &key)
		if seen || err != nil {
			return err
		}
		key, err = q.DeleteMediaMetadata(ctx, sqlc.DeleteMediaMetadataParams{FileID: id, ExpectedVersion: rev})
		if errors.Is(err, pgx.ErrNoRows) {
			return &adminerr.ConflictError{}
		}
		if err != nil {
			return err
		}
		return r.Finish(ctx, q, id, rev, key)
	})
	if err != nil || key == "" {
		return err
	}
	target, _, err := (Storage{DB: l.DB, Identity: store}).Resolve(ctx, l.Key)
	if err != nil {
		return err
	}
	return l.unlinkUnused(ctx, store, key, target)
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
	err = os.Remove(filepath.Join(l.Root, store.String(), rel))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
