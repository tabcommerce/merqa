package assetstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/google/uuid"
)

const MaxThemeObjectBytes = 64 << 20

var (
	ErrObjectMissing   = errors.New("assetstore: object is missing")
	ErrObjectIntegrity = errors.New("assetstore: object does not match its size or SHA-256")
)

type ThemeObjectKind string

const (
	ThemeFile     ThemeObjectKind = "objects"
	ThemePackage  ThemeObjectKind = "packages"
	ThemeSnapshot ThemeObjectKind = "snapshots"
)

type ThemeObjectRef struct {
	Kind       ThemeObjectKind
	Hash       [sha256.Size]byte
	Size       int64
	Generation uuid.UUID
}

func NewThemeObjectRef(kind ThemeObjectKind, body []byte) ThemeObjectRef {
	return ThemeObjectRef{Kind: kind, Hash: sha256.Sum256(body), Size: int64(len(body))}
}

func (r ThemeObjectRef) SHA256() string { return hex.EncodeToString(r.Hash[:]) }

// Key is the immutable generation key in R2.
func (r ThemeObjectRef) Key() string {
	key := string(r.Kind) + "/" + r.SHA256()
	if r.Generation != uuid.Nil {
		key += "/" + r.Generation.String()
	}
	return key
}

func (r ThemeObjectRef) validate() error {
	if r.Kind != ThemeFile && r.Kind != ThemePackage && r.Kind != ThemeSnapshot {
		return errors.New("assetstore: invalid theme object kind")
	}
	if r.Size < 0 || r.Size > MaxThemeObjectBytes {
		return ErrObjectIntegrity
	}
	return nil
}

// ThemeObjects holds private, content-addressed objects. Its callers authorize
// references before reading and coordinate creation/deletion through the database.
//
// Objects are immutable per generation key, so verified bodies are cached in
// process (bounded by bytes); every caller gets its own copy.
type ThemeObjects struct {
	r2    *R2
	slots chan struct{}
	root  string
	cache *objectCache
	reads atomic.Int64
}

// ThemeObjectLanes is how many objects one process reads from R2 at a time. A theme a process has
// not served yet is a few hundred small documents (1 MiB each at most), each its own request of
// about 0.1 s: at 8 lanes the first visitor after a restart waited 5.6 s for them, at 32 lanes
// 1.9 s (demo host, 2026-11-27).
const ThemeObjectLanes = 32

func NewR2ThemeObjects(r2 R2) *ThemeObjects {
	return &ThemeObjects{r2: &r2, slots: make(chan struct{}, ThemeObjectLanes), cache: newObjectCache(DefaultThemeObjectCacheBytes)}
}

func NewDirectoryThemeObjects(root string) *ThemeObjects {
	return &ThemeObjects{root: root, cache: newObjectCache(DefaultThemeObjectCacheBytes)}
}

// StorageReads counts reads that reached storage, including explicit cache bypasses.
func (s *ThemeObjects) StorageReads() int64 { return s.reads.Load() }

func (s *ThemeObjects) SharesR2Bucket(runtime R2) bool {
	if s == nil || s.r2 == nil || s.r2.Bucket != runtime.Bucket {
		return false
	}
	themeEndpoint, themeErr := s.r2.objectEndpoint()
	runtimeEndpoint, runtimeErr := runtime.objectEndpoint()
	return themeErr == nil && runtimeErr == nil && strings.EqualFold(themeEndpoint, runtimeEndpoint)
}

func (s *ThemeObjects) directory(ref ThemeObjectRef) Dir {
	root := filepath.Join(s.root, string(ref.Kind))
	if ref.Generation != uuid.Nil {
		root = filepath.Join(root, ref.Generation.String())
	}
	return Dir{Root: root, Private: true}
}

func (s *ThemeObjects) acquire(ctx context.Context) (func(), error) {
	if s.slots == nil {
		return func() {}, ctx.Err()
	}
	select {
	case s.slots <- struct{}{}:
		return func() { <-s.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *ThemeObjects) Read(ctx context.Context, ref ThemeObjectRef) ([]byte, error) {
	if err := ref.validate(); err != nil {
		return nil, err
	}
	if body, ok := s.cache.get(ref.Key()); ok && int64(len(body)) == ref.Size && sha256.Sum256(body) == ref.Hash {
		return body, nil
	}
	body, err := s.fetch(ctx, ref)
	if err == nil {
		s.cache.put(ref.Key(), body)
	}
	return body, err
}

// ReadGeneration verifies the exact private storage generation against its
// size and hash, without reading or populating the runtime cache.
func (s *ThemeObjects) ReadGeneration(ctx context.Context, ref ThemeObjectRef) ([]byte, error) {
	if ref.Generation == uuid.Nil {
		return nil, ErrObjectIntegrity
	}
	return s.fetch(ctx, ref)
}

func (s *ThemeObjects) fetch(ctx context.Context, ref ThemeObjectRef) ([]byte, error) {
	release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return s.read(ctx, ref)
}

// Present reports whether storage holds an object of the reference's size
// without reading its body (HEAD on R2, stat on disk). Callers use it only for
// objects the database already records as verified.
func (s *ThemeObjects) Present(ctx context.Context, ref ThemeObjectRef) (bool, error) {
	if err := ref.validate(); err != nil {
		return false, err
	}
	if _, ok := s.cache.get(ref.Key()); ok {
		return true, nil
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return false, err
	}
	defer release()
	var size int64
	if s.r2 != nil {
		size, err = s.r2.Size(ctx, ref.Key())
	} else if s.root == "" {
		return false, errors.New("assetstore: theme object directory is not configured")
	} else {
		var info os.FileInfo
		info, err = os.Stat(filepath.Join(s.directory(ref).Root, ref.SHA256()))
		if errors.Is(err, fs.ErrNotExist) {
			err = ErrObjectMissing
		} else if err == nil {
			size = info.Size()
		}
	}
	if errors.Is(err, ErrObjectMissing) {
		return false, nil
	}
	return err == nil && size == ref.Size, err
}

func (s *ThemeObjects) read(ctx context.Context, ref ThemeObjectRef) ([]byte, error) {
	if err := ref.validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.reads.Add(1)
	body, size, err := s.open(ctx, ref)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	if size >= 0 && size != ref.Size {
		return nil, ErrObjectIntegrity
	}
	data, err := io.ReadAll(io.LimitReader(body, ref.Size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != ref.Size || sha256.Sum256(data) != ref.Hash {
		return nil, ErrObjectIntegrity
	}
	return data, nil
}

func (s *ThemeObjects) open(ctx context.Context, ref ThemeObjectRef) (io.ReadCloser, int64, error) {
	if s.r2 != nil {
		return s.r2.Open(ctx, ref.Key())
	}
	if s.root == "" {
		return nil, 0, errors.New("assetstore: theme object directory is not configured")
	}
	f, err := os.Open(filepath.Join(s.directory(ref).Root, ref.SHA256()))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, ErrObjectMissing
	}
	return f, -1, err
}

// Put confirms the bytes after both a successful PUT and an ambiguous response.
// A caller can retry the same reference safely with the same content.
func (s *ThemeObjects) Put(ctx context.Context, ref ThemeObjectRef, body []byte) error {
	if err := ref.validate(); err != nil {
		return err
	}
	if int64(len(body)) != ref.Size || sha256.Sum256(body) != ref.Hash {
		return ErrObjectIntegrity
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.r2 != nil {
		release, err := s.acquire(ctx)
		if err != nil {
			return err
		}
		defer release()
		putErr := s.r2.Put(ctx, ref.Key(), body, "application/octet-stream")
		if putErr == nil {
			return nil
		}
		if _, err := s.read(ctx, ref); err != nil {
			return fmt.Errorf("assetstore: verify theme object after PUT: %w", errors.Join(putErr, err))
		}
		return nil
	}
	if s.root == "" {
		return errors.New("assetstore: theme object directory is not configured")
	}
	return s.directory(ref).Put(ref.Hash, body)
}

func (s *ThemeObjects) Delete(ctx context.Context, ref ThemeObjectRef) error {
	if err := ref.validate(); err != nil {
		return err
	}
	s.cache.remove(ref.Key())
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.r2 != nil {
		release, err := s.acquire(ctx)
		if err != nil {
			return err
		}
		defer release()
		return s.r2.Delete(ctx, ref.Key())
	}
	if s.root == "" {
		return errors.New("assetstore: theme object directory is not configured")
	}
	directory := s.directory(ref)
	if err := directory.Delete(ref.SHA256()); err != nil {
		return err
	}
	if ref.Generation != uuid.Nil {
		if err := os.Remove(directory.Root); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
