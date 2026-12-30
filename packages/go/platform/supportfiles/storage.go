// Package supportfiles stores private support attachments outside public assets.
// Callers authorize the operation and allocate a fresh file ID before writing.
package supportfiles

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"tabcommerce.io/platform/assetstore"
)

const MaxBytes = 5 << 20

var errInvalid = errors.New("invalid or oversized support attachment")

type Store struct {
	dir    string
	remote *assetstore.MerchantS3
}

func Open(assetsDir string, storeID uuid.UUID) (*Store, error) {
	return open(assetsDir, storeID, nil)
}

func open(assetsDir string, storeID uuid.UUID, transport http.RoundTripper) (*Store, error) {
	if storeID == uuid.Nil {
		return nil, errors.New("support attachments require a store ID")
	}
	r := assetstore.R2{
		Endpoint:        os.Getenv("SUPPORT_S3_ENDPOINT"),
		Bucket:          os.Getenv("SUPPORT_S3_BUCKET"),
		AccessKeyID:     os.Getenv("SUPPORT_S3_ACCESS_KEY_ID"),
		SecretAccessKey: os.Getenv("SUPPORT_S3_SECRET_ACCESS_KEY"),
	}
	region := os.Getenv("SUPPORT_S3_REGION")
	configured := region != "" || r.Endpoint != "" || r.Bucket != "" || r.AccessKeyID != "" || r.SecretAccessKey != ""
	managed := os.Getenv("MERQA_MANAGED_MEDIA") == "1"
	theme := assetstore.ThemeObjectConfigFromEnv()
	primaryBucket := theme.Primary() && theme.Directory == ""
	switch os.Getenv("MERQA_SUPPORT_STORAGE") {
	case "private-disk":
		if configured || managed && primaryBucket {
			return nil, errors.New("private-disk support storage conflicts with SUPPORT_S3_* or a managed primary R2 bucket")
		}
		// Archive commands pass the raw environment value. Match the service configs.
		assetsDir = strings.TrimSpace(assetsDir)
	case "":
		if managed {
			if configured || !primaryBucket {
				return nil, errors.New("managed support attachments require the primary private R2 bucket")
			}
			r, region, configured = theme.R2, "auto", true
		}
	default:
		return nil, errors.New("MERQA_SUPPORT_STORAGE must be empty or private-disk")
	}
	if configured {
		for _, key := range []string{"MEDIA_R2_PUBLIC_BUCKET", "MEDIA_R2_STAGING_BUCKET", "R2_BUCKET", "REVIEW_R2_BUCKET"} {
			if r.Bucket != "" && strings.EqualFold(r.Bucket, strings.TrimSpace(os.Getenv(key))) {
				return nil, errors.New("support attachments require a private bucket separate from media and reviews")
			}
		}
		r.HTTP = &http.Client{Transport: transport}
		remote, err := assetstore.NewSupportS3(storeID, r, region)
		if err != nil {
			return nil, err
		}
		return &Store{remote: remote}, nil
	}
	if strings.TrimSpace(assetsDir) == "" {
		return nil, errors.New("support attachments require an assets directory")
	}
	private := filepath.Clean(assetsDir) + ".private"
	support := filepath.Join(private, "support")
	dir := filepath.Join(support, storeID.String())
	// Reject an alias into a different store even if it is outside public assets.
	for _, part := range []string{private, support, dir} {
		info, err := os.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, errors.New("invalid private support directory")
		}
	}
	if err := assetstore.ValidatePrivateRoot(dir, assetsDir); err != nil {
		return nil, errors.New("support attachments must be outside public assets")
	}
	return &Store{dir: dir}, nil
}

// Put writes the output of Prepare. The caller only publishes the file ID
// after Put succeeds. A failed upload can be removed by the same ID.
func (s *Store) Put(ctx context.Context, id uuid.UUID, data []byte) error {
	if id == uuid.Nil || len(data) == 0 || len(data) > MaxBytes {
		return errInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.remote != nil {
		return s.remote.Put(ctx, s.remote.Prefix()+id.String(), data, "application/octet-stream")
	}
	return s.putLocal(id, bytes.NewReader(data))
}

func (s *Store) putLocal(id uuid.UUID, src io.Reader) error {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	return s.withLocalFile(id, func(root *os.Root, tmp string) error {
		file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(file, src)
		if err == nil {
			err = file.Sync()
		}
		if err = errors.Join(err, file.Close()); err == nil {
			// Publish complete bytes without replacing an existing attachment.
			err = root.Link(tmp, id.String())
		}
		if cleanupErr := root.Remove(tmp); cleanupErr != nil {
			return cleanupErr
		}
		return err
	})
}

// Both restore retries and reservation cleanup know the attachment ID. Lock
// the private directory across processes so neither can unlink a live upload.
// A crash releases the lock. Unlink stale staging names before creating a new
// file, as an interrupted publication may have linked one to the final ID.
func (s *Store) withLocalFile(id uuid.UUID, fn func(*os.Root, string) error) error {
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	tmp := ".upload-" + id.String()
	if err := root.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	err = fn(root, tmp)
	// Callers may accept ErrExist or ErrNotExist for idempotent retries.
	// Never let either sentinel hide a failed directory sync.
	if syncErr := dir.Sync(); syncErr != nil {
		return syncErr
	}
	return err
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) ([]byte, error) {
	if id == uuid.Nil {
		return nil, errInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var f io.ReadCloser
	var err error
	if s.remote != nil {
		f, _, err = s.remote.Open(ctx, s.remote.Prefix()+id.String())
	} else {
		f, err = os.OpenInRoot(s.dir, id.String())
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) == 0 || len(body) > MaxBytes {
		return nil, errInvalid
	}
	return body, nil
}

func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	if id == uuid.Nil {
		return errInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.remote != nil {
		return s.remote.Delete(ctx, s.remote.Prefix()+id.String())
	}
	err := s.withLocalFile(id, func(root *os.Root, _ string) error {
		return root.Remove(id.String())
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
