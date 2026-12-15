package assetstore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ProjectedSize counts every physical byte in a private flat directory, including untracked bodies
// and interrupted writes, with the named body replaced by size. Callers serialize it with writes.
func (d Dir) ProjectedSize(shaHex string, size int64) (int64, error) {
	if !d.Private || !shaPattern.MatchString(shaHex) || size < 0 {
		return 0, errors.New("assetstore: private content digest and nonnegative size required")
	}
	entries, err := os.ReadDir(d.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return size, nil
	}
	if err != nil {
		return 0, err
	}
	total := size
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return 0, err
		}
		if !info.Mode().IsRegular() {
			return 0, errors.New("assetstore: unexpected non-regular private entry")
		}
		if entry.Name() != shaHex {
			total += info.Size()
		}
	}
	return total, nil
}

// OldPrivateEntries lists possible orphan names before the collector takes the writer lock.
func (d Dir) OldPrivateEntries(before time.Time) ([]string, error) {
	if !d.Private {
		return nil, errors.New("assetstore: orphan collection requires a private directory")
	}
	entries, err := os.ReadDir(d.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if !privateGCName(name) {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() && !info.ModTime().After(before) {
			names = append(names, name)
		}
	}
	return names, nil
}

func privateGCName(name string) bool {
	return filepath.IsLocal(name) && filepath.Base(name) == name && (shaPattern.MatchString(name) || strings.HasPrefix(name, ".put-"))
}

// DeleteOldPrivateEntry rechecks the age and type under the caller's writer lock.
// An upload may have replaced the file since the directory scan.
func (d Dir) DeleteOldPrivateEntry(name string, before time.Time) error {
	if !d.Private || !privateGCName(name) {
		return errors.New("assetstore: invalid private GC entry")
	}
	path := filepath.Join(d.Root, name)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.ModTime().After(before) {
		return nil
	}
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// CollectUntracked removes old entries for callers already holding the artifact writer lock.
func (d Dir) CollectUntracked(known []string, before time.Time) error {
	names, err := d.OldPrivateEntries(before)
	if err != nil {
		return err
	}
	tracked := make(map[string]bool, len(known))
	for _, name := range known {
		tracked[name] = true
	}
	var errs []error
	for _, name := range names {
		if !tracked[name] {
			if err := d.DeleteOldPrivateEntry(name, before); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
