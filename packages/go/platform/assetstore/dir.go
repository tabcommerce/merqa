// Package assetstore stores theme assets by content hash (architecture
// §4.2). Bodies are immutable: a path is <sha256 hex>, so writers never
// overwrite and readers cache forever.
//
// ponytail: theme assets still use only the local directory backend (Dir).
// Production serves assets from R2 at assets.<platform domain>/<sha256>/<filename>.
// Upgrade path: write them through R2 (r2.go, already used for regional runtime
// objects) when deploying; the URL shape is unchanged.
package assetstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"tabcommerce.io/platform/fsync"
)

var shaPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Dir keeps asset bodies as files named by their sha256 in Root.
type Dir struct {
	Root string
	// Private is for non-public artifacts in a separate directory, never public theme assets.
	Private bool
}

// Put stores body under its sha256. Valid existing bodies are reused; corrupt bodies are atomically repaired.
func (d Dir) Put(sum [32]byte, body []byte) error {
	if sha256.Sum256(body) != sum {
		return errors.New("assetstore: body does not match its sha256")
	}
	dirMode, fileMode := fs.FileMode(0o755), fs.FileMode(0o644)
	if d.Private {
		dirMode, fileMode = 0o700, 0o600
	}
	if err := os.MkdirAll(d.Root, dirMode); err != nil {
		return err
	}
	if d.Private {
		if err := os.Chmod(d.Root, dirMode); err != nil {
			return err
		}
	}
	target := filepath.Join(d.Root, hex.EncodeToString(sum[:]))
	if existing, err := os.ReadFile(target); err == nil && bytes.Equal(existing, body) {
		return os.Chmod(target, fileMode)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(d.Root, ".put-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(fileMode); err != nil {
		tmp.Close()
		return err
	}
	if err := fsync.File(tmp); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		return err
	}
	dir, err := os.Open(d.Root)
	if err != nil {
		return err
	}
	defer dir.Close()
	return fsync.File(dir)
}

// Path returns the file holding the asset with this hex sha256.
func (d Dir) Path(shaHex string) (string, error) {
	if !shaPattern.MatchString(shaHex) {
		return "", fmt.Errorf("assetstore: invalid sha256 %q", shaHex)
	}
	p := filepath.Join(d.Root, shaHex)
	if _, err := os.Stat(p); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fs.ErrNotExist
		}
		return "", err
	}
	return p, nil
}

// Delete removes exactly a content-addressed body. A missing body is already collected.
func (d Dir) Delete(shaHex string) error {
	if !shaPattern.MatchString(shaHex) {
		return fmt.Errorf("assetstore: invalid sha256 %q", shaHex)
	}
	err := os.Remove(filepath.Join(d.Root, shaHex))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
