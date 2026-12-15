package assetstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// Feed versions belong to one store, market and language. Jobs switches its database pointer only after PutFeed succeeds.
func feedKey(link uuid.UUID, hash string) (string, error) {
	if link == uuid.Nil || !shaPattern.MatchString(hash) {
		return "", errors.New("invalid feed reference")
	}
	return "feeds/" + link.String() + "/" + hash, nil
}

func (s *ThemeObjects) PutFeed(ctx context.Context, link uuid.UUID, sum [sha256.Size]byte, size int64, src io.ReadSeeker) error {
	if s == nil {
		return errors.New("private storage unavailable")
	}
	key, err := feedKey(link, hex.EncodeToString(sum[:]))
	if err != nil {
		return err
	}
	if _, err = src.Seek(0, 0); err != nil {
		return err
	}
	if s.r2 != nil {
		response, err := s.r2.signedRequest(ctx, http.MethodPut, "/"+s.r2.Bucket+"/"+key, "", src, size, hex.EncodeToString(sum[:]), "application/rss+xml", map[string]string{"cache-control": "private"}, true)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		if response.StatusCode/100 != 2 {
			return r2Status(http.MethodPut, response.StatusCode)
		}
		return nil
	}
	target := filepath.Join(s.root, filepath.FromSlash(key))
	if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	// Each writer owns its inode even if its database session lock disappears.
	f, err := os.CreateTemp(filepath.Dir(target), filepath.Base(target)+".partial-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	n, err := io.Copy(f, feedReader{ctx, src})
	if err == nil && n != size {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Rename(f.Name(), target)
}

// Stop a directory upload at its transfer deadline, including during a large local copy.
type feedReader struct {
	ctx context.Context
	src io.Reader
}

func (r feedReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(buf)
}

func (s *ThemeObjects) OpenFeed(ctx context.Context, link uuid.UUID, hash string) (io.ReadCloser, int64, error) {
	if s == nil {
		return nil, 0, errors.New("private storage unavailable")
	}
	key, err := feedKey(link, hash)
	if err != nil {
		return nil, 0, err
	}
	if s.r2 != nil {
		return s.r2.Open(ctx, key)
	}
	f, err := os.Open(filepath.Join(s.root, filepath.FromSlash(key)))
	if err != nil {
		return nil, 0, err
	}
	stat, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, stat.Size(), nil
}
func (s *ThemeObjects) DeleteFeed(ctx context.Context, link uuid.UUID, hash string) error {
	if hash == "" {
		return nil
	}
	if s == nil {
		return errors.New("private storage unavailable")
	}
	key, err := feedKey(link, hash)
	if err != nil {
		return err
	}
	if s.r2 != nil {
		return s.r2.Delete(ctx, key)
	}
	target := filepath.Join(s.root, filepath.FromSlash(key))
	dir := filepath.Dir(target)
	// Old writers used a fixed .partial name. Reclaim both staging formats.
	if err := readFeedDirectory(ctx, dir, func(entry os.DirEntry) error {
		name := entry.Name()
		if name != hash+".partial" && !strings.HasPrefix(name, hash+".partial-") {
			return nil
		}
		return removeFeedFile(filepath.Join(dir, name))
	}); err != nil {
		return err
	}
	return removeFeedFile(target)
}

func removeFeedFile(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// FeedDirectoryStorage uses a second local file during the atomic PUT.
func (s *ThemeObjects) FeedDirectoryStorage() bool { return s != nil && s.r2 == nil }

// FeedObjects shares the configured private backend, or keeps feed files beside the public asset tree.
func FeedObjects(configured *ThemeObjects, assetsDir string) *ThemeObjects {
	if configured != nil || assetsDir == "" {
		return configured
	}
	return NewDirectoryThemeObjects(filepath.Clean(assetsDir) + ".private")
}
