package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

// Library objects are immutable. Link the same inode into the replacement
// namespace, check its identity, and retain every original until commit.
func rekeyLocalMedia(ctx context.Context, dir string, old, next uuid.UUID, cleanup bool) error {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	source, dest := old.String(), next.String()
	info, err := root.Lstat(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("invalid source media directory")
	}
	if cleanup {
		return root.RemoveAll(source)
	}
	return fs.WalkDir(root.FS(), source, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(source, name)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if entry.IsDir() {
			if err := root.Mkdir(target, 0755); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			info, err := root.Lstat(target)
			if err != nil {
				return err
			}
			if !info.IsDir() {
				return fmt.Errorf("invalid replacement media directory %s", target)
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return errors.New("invalid local media object")
		}
		if err := root.Link(name, target); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		original, err := entry.Info()
		if err != nil {
			return err
		}
		replacement, err := root.Lstat(target)
		if err != nil {
			return err
		}
		if !os.SameFile(original, replacement) {
			return errors.New("local replacement object differs")
		}
		return nil
	})
}
