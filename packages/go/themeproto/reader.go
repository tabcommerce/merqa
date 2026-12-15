package themeproto

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
)

type Reader interface {
	AssetURL(ctx context.Context, path string) string
	FileURL(ctx context.Context, path string) string
	GetIcon(ctx context.Context, name string) (string, error)
	ThemeFileExists(ctx context.Context, path string) (bool, error)
	GetThemeFile(ctx context.Context, path string) ([]byte, error)
	ListFiles(ctx context.Context, prefix string) ([]string, error)
}

// Memoizer is a Reader whose files never change (one stored version of a theme). What is derived
// from its files alone may be kept on it: Memo returns what compute returned the first time it
// succeeded for key, to every later caller and from any goroutine, so nobody may change that value.
// A failure is not kept (a file may be unreadable only for the moment).
type Memoizer interface {
	Memo(key string, compute func() (any, error)) (any, error)
}

// MemoStore is a Memoizer for such a Reader to embed. It keeps at most memoEntries values: the
// keys are a theme's own template names, but an unusual one must not grow it without end; past
// the limit an answer is computed each time. Concurrent callers share the first
// successful computation. Computations may depend on other keys, never on themselves.
type MemoStore struct {
	mu   sync.Mutex
	kept map[string]*memoEntry
}

type memoEntry struct {
	ready chan struct{}
	value any
}

const memoEntries = 512

func (m *MemoStore) Memo(key string, compute func() (any, error)) (any, error) {
	for {
		m.mu.Lock()
		if e := m.kept[key]; e != nil {
			ready := e.ready
			if ready == nil {
				m.mu.Unlock()
				return e.value, nil
			}
			m.mu.Unlock()
			<-ready
			continue // Retry with our own context if the first reader failed.
		}
		if len(m.kept) >= memoEntries {
			m.mu.Unlock()
			return compute()
		}
		if m.kept == nil {
			m.kept = make(map[string]*memoEntry)
		}
		e := &memoEntry{ready: make(chan struct{})}
		m.kept[key] = e
		m.mu.Unlock()

		// Release waiters even if compute panics. Never retain the callback.
		ok := false
		defer func() {
			m.mu.Lock()
			if !ok {
				delete(m.kept, key)
			}
			close(e.ready)
			e.ready = nil
			m.mu.Unlock()
		}()
		v, err := compute()
		if err == nil {
			e.value = v
			ok = true
		}
		return v, err
	}
}

type NoopReader struct{}

func (NoopReader) AssetURL(_ context.Context, path string) string { return path }
func (NoopReader) FileURL(_ context.Context, path string) string  { return path }
func (NoopReader) GetIcon(_ context.Context, _ string) (string, error) {
	return "", ErrIconNotFound
}
func (NoopReader) ThemeFileExists(_ context.Context, _ string) (bool, error) { return false, nil }
func (NoopReader) GetThemeFile(_ context.Context, _ string) ([]byte, error) {
	return nil, ErrThemeFileNotFound
}
func (NoopReader) ListFiles(_ context.Context, _ string) ([]string, error) { return nil, nil }

// FSReader serves theme files from a directory on disk (tests, local theme
// development).
type FSReader struct {
	Root string
}

// OverlayReader serves request-scoped theme files from memory and falls
// back to a stored theme. The editor preview renders unsaved files this way
// without writing them into the theme (architecture §4.4).
type OverlayReader struct {
	Base  Reader
	Files map[string][]byte
}

func cleanThemePath(p string) string {
	return strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(p, "\\", "/")), "/")
}

func (r OverlayReader) AssetURL(ctx context.Context, p string) string { return r.Base.AssetURL(ctx, p) }
func (r OverlayReader) FileURL(ctx context.Context, p string) string  { return r.Base.FileURL(ctx, p) }
func (r OverlayReader) GetIcon(ctx context.Context, name string) (string, error) {
	body, err := r.GetThemeFile(ctx, "snippets/icon-"+name+".liquid")
	if err != nil {
		return "", ErrIconNotFound
	}
	return string(body), nil
}
func (r OverlayReader) ThemeFileExists(ctx context.Context, p string) (bool, error) {
	if _, ok := r.Files[cleanThemePath(p)]; ok {
		return true, nil
	}
	return r.Base.ThemeFileExists(ctx, p)
}
func (r OverlayReader) GetThemeFile(ctx context.Context, p string) ([]byte, error) {
	if body, ok := r.Files[cleanThemePath(p)]; ok {
		return body, nil
	}
	return r.Base.GetThemeFile(ctx, p)
}
func (r OverlayReader) ListFiles(ctx context.Context, prefix string) ([]string, error) {
	base, err := r.Base.ListFiles(ctx, prefix)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(base)+len(r.Files))
	out := append([]string(nil), base...)
	for _, p := range out {
		seen[p] = true
	}
	prefix = strings.TrimSuffix(cleanThemePath(prefix), "/") + "/"
	for p := range r.Files {
		if strings.HasPrefix(p, prefix) && !strings.Contains(strings.TrimPrefix(p, prefix), "/") && !seen[p] {
			out = append(out, p)
		}
	}
	return out, nil
}

func (r FSReader) resolve(p string) (string, error) {
	if strings.ContainsAny(p, "\\\x00") {
		return "", ErrThemeFileNotFound
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", ErrThemeFileNotFound
		}
	}
	clean := path.Clean("/" + p)
	return filepath.Join(r.Root, filepath.FromSlash(strings.TrimPrefix(clean, "/"))), nil
}

func (r FSReader) AssetURL(_ context.Context, p string) string {
	return "/assets/" + strings.TrimPrefix(p, "/")
}

func (r FSReader) FileURL(_ context.Context, p string) string {
	return "/assets/" + strings.TrimPrefix(p, "/")
}

func (r FSReader) GetIcon(ctx context.Context, name string) (string, error) {
	body, err := r.GetThemeFile(ctx, "snippets/icon-"+name+".liquid")
	if err != nil {
		return "", ErrIconNotFound
	}
	return string(body), nil
}

func (r FSReader) ThemeFileExists(_ context.Context, p string) (bool, error) {
	full, err := r.resolve(p)
	if err != nil {
		return false, err
	}
	_, statErr := os.Stat(full)
	return statErr == nil, nil
}

func (r FSReader) GetThemeFile(_ context.Context, p string) ([]byte, error) {
	full, err := r.resolve(p)
	if err != nil {
		return nil, err
	}
	body, err := os.ReadFile(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrThemeFileNotFound
		}
		return nil, err
	}
	return body, nil
}

func (r FSReader) ListFiles(_ context.Context, prefix string) ([]string, error) {
	dir, err := r.resolve(prefix)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		out = append(out, path.Join(prefix, e.Name()))
	}
	return out, nil
}

var ErrThemeFileNotFound = errors.New("renderkit: theme file not found")
var ErrIconNotFound = errors.New("renderkit: icon not found")
