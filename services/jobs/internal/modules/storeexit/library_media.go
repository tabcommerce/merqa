package storeexit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/downloads"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/platform/supportfiles"
)

// MediaFile describes one immutable native library object in the same SQL
// snapshot as commerce.media_files. Aliases may reference the same object.
type MediaFile struct {
	Key    string `json:"key"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	MIME   string `json:"mime"`
}

func (m MediaFile) Valid(id uuid.UUID) bool {
	sum, err := hex.DecodeString(m.SHA256)
	parts := strings.Split(m.Key, "/")
	if err != nil || len(sum) != 32 || hex.EncodeToString(sum) != m.SHA256 {
		return false
	}
	if len(parts) == 3 && parts[0] == "support" {
		file, err := uuid.Parse(parts[2])
		return err == nil && file != uuid.Nil && file.String() == parts[2] && parts[1] == id.String() && m.Size > 0 && m.Size <= supportfiles.MaxBytes
	}
	if len(parts) == 3 && parts[0] == "downloads" {
		file, err := uuid.Parse(parts[1])
		return err == nil && file != uuid.Nil && parts[1] == file.String() && parts[2] == m.SHA256 && m.Size > 0 && m.Size <= downloads.MaxBytes && m.MIME == "application/octet-stream"
	}
	if len(parts) == 2 && parts[0] == "fonts" {
		return parts[1] == m.SHA256 && m.Size > 0 && m.Size <= 30<<20
	}
	if len(parts) == 5 && parts[0] == "stores" {
		_, e := uuid.Parse(parts[3])
		ext := path.Ext(parts[4])
		return parts[1] == id.String() && parts[2] == "uploads" && e == nil && strings.TrimSuffix(parts[4], ext) == m.SHA256 && slices.Contains([]string{".pdf", ".png", ".jpg", ".webp", ".gif", ".avif", ".mp4", ".webm"}, ext) && m.Size > 0 && m.Size <= 100<<20
	}
	return err == nil && len(sum) == 32 && m.Size > 0 && m.Size <= 20<<20 && len(parts) == 4 && parts[0] == "media" && parts[1] == id.String() && parts[2] == m.SHA256 && filepath.IsLocal(parts[3]) && path.Clean(m.Key) == m.Key && !strings.Contains(m.Key, "\\")
}
func mediaInventory(ctx context.Context, tx pgx.Tx, id uuid.UUID, cutoff time.Time) ([]MediaFile, error) {
	full, _ := ctx.Value(instanceModeKey{}).(bool)
	rows, err := sqlc.New(tx).ArchiveMediaInventory(ctx, sqlc.ArchiveMediaInventoryParams{FullInstance: full, StoreID: id, Cutoff: pgtype.Timestamptz{Time: cutoff, Valid: true}})
	if err != nil {
		return nil, err
	}
	items := make([]MediaFile, 0, len(rows))
	for _, row := range rows {
		m := MediaFile{Key: row.ObjectKey, Size: row.Bytes, SHA256: row.Digest, MIME: row.Mime}
		if row.Kind == 2 {
			m.SHA256 = strings.TrimSuffix(path.Base(m.Key), path.Ext(m.Key))
		}
		if !m.Valid(id) || row.Kind == 0 && len(items) > 0 && items[len(items)-1].Key == m.Key {
			return nil, ErrInvalidBundle
		}
		items = append(items, m)
	}
	return items, nil
}

type libraryObjects interface {
	Open(context.Context, string) (io.ReadCloser, int64, error)
	Put(context.Context, string, []byte, string) error
}
type Library struct {
	remote libraryObjects
	assets string
}

func publicMedia() assetstore.R2 {
	return assetstore.R2{Bucket: os.Getenv("MEDIA_R2_PUBLIC_BUCKET"), Endpoint: os.Getenv("MEDIA_R2_PUBLIC_ENDPOINT"), AccessKeyID: os.Getenv("MEDIA_R2_PUBLIC_ACCESS_KEY_ID"), SecretAccessKey: os.Getenv("MEDIA_R2_PUBLIC_SECRET_ACCESS_KEY")}
}
func (m MediaFile) ArchivePath() string {
	if strings.HasPrefix(m.Key, "downloads/") || strings.HasPrefix(m.Key, "support/") {
		return "private/" + m.Key
	}
	if strings.HasPrefix(m.Key, "media/") {
		return m.Key
	}
	return "media/" + m.Key
}

// Published uploads can have a different size from the untrusted staging upload.
func sizePublishedMedia(ctx context.Context, media []MediaFile) error {
	for i, m := range media {
		if !strings.HasPrefix(m.Key, "stores/") {
			continue
		}
		r, size, err := publicMedia().Open(ctx, m.Key)
		if err != nil {
			return err
		}
		r.Close()
		if size < 1 || size > 100<<20 {
			return ErrInvalidBundle
		}
		media[i].Size = size
	}
	return nil
}
func OpenLibrary(ctx context.Context, db *pgxpool.Pool, id uuid.UUID, key *sealedbox.PrivateKey) (Library, error) {
	profile, err := exitrestore.New(db).ArchiveMediaStorage(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Library{}, err
	}
	if err == nil {
		if profile.State == "active" && profile.Backend == "s3" {
			cfg := assetstore.S3Config{Endpoint: profile.Endpoint, Region: profile.Region, Bucket: profile.Bucket, PublicBase: profile.PublicBaseUrl, PathStyle: profile.PathStyle}
			s, e := assetstore.OpenMerchantS3(id, cfg, key, profile.SealedCredentials)
			return Library{remote: s}, e
		}
		if profile.State != "active" {
			s, _, e := assetstore.PreviousMediaStorage(id, profile.Previous, key)
			if e != nil {
				return Library{}, e
			}
			if s != nil {
				return Library{remote: s}, nil
			}
		}
	}
	if bucket := os.Getenv("MEDIA_R2_PUBLIC_BUCKET"); bucket != "" {
		return Library{remote: assetstore.R2{Bucket: bucket, Endpoint: os.Getenv("MEDIA_R2_PUBLIC_ENDPOINT"), AccessKeyID: os.Getenv("MEDIA_R2_PUBLIC_ACCESS_KEY_ID"), SecretAccessKey: os.Getenv("MEDIA_R2_PUBLIC_SECRET_ACCESS_KEY")}}, nil
	}
	dir := os.Getenv("ASSETS_DIR")
	if dir == "" {
		return Library{}, errors.New("ASSETS_DIR required for local media")
	}
	return Library{assets: dir}, nil
}

// CopyVerified streams the bounded object and compares the database receipt.
func (l Library) CopyVerified(ctx context.Context, id uuid.UUID, m MediaFile, out io.Writer) error {
	if !m.Valid(id) {
		return ErrInvalidBundle
	}
	var r io.ReadCloser
	var err error
	if strings.HasPrefix(m.Key, "support/") {
		store, e := supportfiles.Open(os.Getenv("ASSETS_DIR"), id)
		if e != nil {
			return e
		}
		data, e := store.Get(ctx, uuid.MustParse(path.Base(m.Key)))
		if e != nil {
			return e
		}
		r = io.NopCloser(bytes.NewReader(data))
	} else if strings.HasPrefix(m.Key, "downloads/") {
		r, err = downloads.OpenObject(uuid.MustParse(strings.Split(m.Key, "/")[1]), m.SHA256, m.Size)
	} else if strings.HasPrefix(m.Key, "fonts/") {
		p, e := (assetstore.Dir{Root: os.Getenv("ASSETS_DIR")}).Path(m.SHA256)
		if e != nil {
			return e
		}
		r, err = os.Open(p)
	} else if strings.HasPrefix(m.Key, "stores/") {
		r, _, err = publicMedia().Open(ctx, m.Key)
	} else if l.remote != nil {
		r, _, err = l.remote.Open(ctx, m.Key)
	} else {
		var root *os.Root
		root, err = os.OpenRoot(l.assets)
		if err == nil {
			defer root.Close()
			r, err = root.Open(m.Key)
		}
	}
	if err != nil {
		return err
	}
	defer r.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(r, m.Size+1))
	if err == nil && (n != m.Size || fmt.Sprintf("%x", h.Sum(nil)) != m.SHA256) {
		return ErrInvalidBundle
	}
	return err
}
func (l Library) Install(ctx context.Context, id uuid.UUID, m MediaFile, body []byte) error {
	if !m.Valid(id) || int64(len(body)) != m.Size || fmt.Sprintf("%x", sha256.Sum256(body)) != m.SHA256 {
		return ErrInvalidBundle
	}
	if strings.HasPrefix(m.Key, "support/") {
		store, e := supportfiles.Open(os.Getenv("ASSETS_DIR"), id)
		if e != nil {
			return e
		}
		return store.Put(ctx, uuid.MustParse(path.Base(m.Key)), body)
	}
	if strings.HasPrefix(m.Key, "downloads/") {
		return downloads.InstallObject(uuid.MustParse(strings.Split(m.Key, "/")[1]), m.SHA256, m.Size, bytes.NewReader(body))
	}
	if strings.HasPrefix(m.Key, "fonts/") {
		return (assetstore.Dir{Root: os.Getenv("ASSETS_DIR")}).Put(sha256.Sum256(body), body)
	}
	if strings.HasPrefix(m.Key, "stores/") {
		return publicMedia().PutImmutable(ctx, m.Key, body, m.MIME, "inline")
	}
	if l.remote != nil {
		return l.remote.Put(ctx, m.Key, body, m.MIME)
	}
	root, err := os.OpenRoot(l.assets)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = root.MkdirAll(path.Dir(m.Key), 0700); err != nil {
		return err
	}
	// Publish only complete bytes. A prior interrupted open can safely retry.
	tmp := path.Join(path.Dir(m.Key), ".restore-"+uuid.NewString())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(body)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return root.Rename(tmp, m.Key)
}
