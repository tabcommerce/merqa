package downloads

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/fsync"
)

// The private tree is a sibling of ASSETS_DIR, never a media key. All
// operations use one flat, generated name, never an uploaded filename.
func privateRoot(create bool) (*os.Root, error) {
	assets := os.Getenv("ASSETS_DIR")
	if assets == "" {
		return nil, errors.New("digital delivery requires ASSETS_DIR")
	}
	dir := filepath.Join(filepath.Clean(assets)+".private", "downloads")
	if err := assetstore.ValidatePrivateRoot(dir, assets); err != nil {
		return nil, err
	}
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	return os.OpenRoot(dir)
}

func objectName(id uuid.UUID, digest string) (string, error) {
	sum, err := hex.DecodeString(digest)
	if err != nil || len(sum) != sha256.Size || id == uuid.Nil || hex.EncodeToString(sum) != digest {
		return "", ErrInvalid
	}
	return id.String() + "." + digest, nil
}

// InstallObject publishes a verified, durable body before its metadata is
// made available. It also serves archive restore, outside SQL transactions.
func InstallObject(id uuid.UUID, digest string, size int64, r io.Reader) error {
	name, err := objectName(id, digest)
	if err != nil || size <= 0 || size > MaxBytes {
		return ErrInvalid
	}
	root, err := privateRoot(true)
	if err != nil {
		return err
	}
	defer root.Close()
	// One staging path per immutable version allows cleanup after a crash.
	tmp := ".upload-" + name
	if info, e := root.Lstat(tmp); e == nil && time.Since(info.ModTime()) > time.Hour {
		if err := root.Remove(tmp); err != nil {
			return err
		}
	}
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, size+1))
	if err == nil && (n != size || hex.EncodeToString(h.Sum(nil)) != digest) {
		err = ErrInvalid
	}
	if err == nil {
		err = fsync.File(f)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = root.Rename(tmp, name); err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return fsync.File(dir)
}

// OpenObject verifies the exact descriptor used by the response. A missing,
// truncated or corrupted object must fail before sending the first byte.
func OpenObject(id uuid.UUID, digest string, size int64) (*os.File, error) {
	name, err := objectName(id, digest)
	if err != nil || size <= 0 || size > MaxBytes {
		return nil, ErrInvalid
	}
	root, err := privateRoot(false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(file, size+1))
	if err == nil && (n != size || hex.EncodeToString(h.Sum(nil)) != digest) {
		err = ErrInvalid
	}
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// RemoveObject is safe to retry after an interrupted cleanup.
func RemoveObject(id uuid.UUID, digest string) error {
	name, err := objectName(id, digest)
	if err != nil {
		return err
	}
	root, err := privateRoot(false)
	if err == nil {
		defer root.Close()
		if e := root.Remove(".upload-" + name); e != nil && !errors.Is(e, fs.ErrNotExist) {
			return e
		}
		err = root.Remove(name)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
