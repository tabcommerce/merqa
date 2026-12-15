package assetstore

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"
)

type FeedObjectPage struct {
	Keys []string
	Next string
}

// FeedObjectVersion admits only the exact immutable namespace. A directory PUT can also leave
// staging files for the same version; DELETE handles unique and legacy staging names.
func (s *ThemeObjects) FeedObjectVersion(key string) (uuid.UUID, string, bool) {
	parts := strings.Split(key, "/")
	if len(parts) != 3 || parts[0] != "feeds" {
		return uuid.Nil, "", false
	}
	id, err := uuid.Parse(parts[1])
	hash := parts[2]
	if s.FeedDirectoryStorage() {
		hash, _, _ = strings.Cut(strings.TrimSuffix(hash, ".partial"), ".partial-")
	}
	return id, hash, err == nil && id != uuid.Nil && id.String() == parts[1] && shaPattern.MatchString(hash)
}

// ListFeedObjects reads one page. The last raw key is a stable resume position even while GC
// removes earlier files. Callers supply a deadline, including for local directory enumeration.
func (s *ThemeObjects) ListFeedObjects(ctx context.Context, after string, limit int) (FeedObjectPage, error) {
	if s == nil || limit < 1 || limit > 100 || (after != "" && (!strings.HasPrefix(after, "feeds/") || len(after) > 1024)) {
		return FeedObjectPage{}, errors.New("invalid feed inventory bounds")
	}
	if s.r2 != nil {
		return s.r2.listPage(ctx, "feeds/", after, limit)
	}
	root := filepath.Join(s.root, "feeds")
	var keys []string
	err := readFeedDirectory(ctx, root, func(entry os.DirEntry) error {
		id, err := uuid.Parse(entry.Name())
		if !entry.IsDir() || err != nil || id == uuid.Nil || id.String() != entry.Name() {
			return nil
		}
		prefix := "feeds/" + entry.Name() + "/"
		if prefix < after && !strings.HasPrefix(after, prefix) || len(keys) > limit && prefix > keys[limit] {
			return nil
		}
		return readFeedDirectory(ctx, filepath.Join(root, entry.Name()), func(file os.DirEntry) error {
			key := prefix + file.Name()
			if !file.Type().IsRegular() || key <= after {
				return nil
			}
			if _, _, ok := s.FeedObjectVersion(key); !ok {
				return nil
			}
			i, _ := slices.BinarySearch(keys, key)
			if i <= limit {
				keys = slices.Insert(keys, i, key)
				keys = keys[:min(len(keys), limit+1)]
			}
			return nil
		})
	})
	if err != nil {
		return FeedObjectPage{}, err
	}
	page := FeedObjectPage{Keys: keys}
	if len(keys) > limit {
		page.Keys = keys[:limit]
		page.Next = keys[limit-1]
	}
	return page, nil
}

func readFeedDirectory(ctx context.Context, path string, visit func(os.DirEntry) error) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		items, err := f.ReadDir(64)
		for _, entry := range items {
			if e := visit(entry); e != nil {
				return e
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
