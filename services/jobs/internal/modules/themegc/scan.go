package themegc

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Streaming cursors bound memory and eventually visit large directories.
// Restarting starts a new scan; the persistent grace markers make this safe.
type directoryCursor struct{ file *os.File }

func (c *directoryCursor) close() {
	if c.file != nil {
		c.file.Close()
		c.file = nil
	}
}
func (c *directoryCursor) read(path string, n int) ([]os.DirEntry, error) {
	if c.file == nil {
		f, e := os.Open(path)
		if errors.Is(e, fs.ErrNotExist) {
			return nil, nil
		}
		if e != nil {
			return nil, e
		}
		c.file = f
	}
	entries, e := c.file.ReadDir(n)
	if errors.Is(e, io.EOF) {
		c.close()
		return entries, nil
	}
	if e != nil {
		c.close()
	}
	return entries, e
}

type stage struct {
	store, operation uuid.UUID
	path             string
	modified         time.Time
	detached         bool
}
type stagingCursor struct {
	stores     directoryCursor
	operations directoryCursor
	store      uuid.UUID
}

func (c *stagingCursor) close() { c.stores.close(); c.operations.close() }
func (c *stagingCursor) read(root string, budget int) ([]stage, error) {
	var out []stage
	for visited := 0; visited < budget; visited++ {
		if c.operations.file == nil {
			entries, e := c.stores.read(root, 1)
			if e != nil {
				return nil, e
			}
			if len(entries) == 0 {
				break
			}
			entry := entries[0]
			id, e := uuid.Parse(entry.Name())
			if e != nil || entry.Name() != id.String() || !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			c.store = id
			f, e := os.Open(filepath.Join(root, id.String()))
			if errors.Is(e, fs.ErrNotExist) {
				continue
			}
			if e != nil {
				return nil, e
			}
			c.operations.file = f
		}
		entries, e := c.operations.read(filepath.Join(root, c.store.String()), 1)
		if e != nil {
			return nil, e
		}
		if len(entries) == 0 {
			continue
		}
		entry := entries[0]
		name, detached := strings.CutPrefix(entry.Name(), ".gc-")
		id, e := uuid.Parse(name)
		if e != nil || name != id.String() || !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, e := entry.Info()
		if errors.Is(e, fs.ErrNotExist) {
			continue
		}
		if e != nil {
			return nil, e
		}
		out = append(out, stage{store: c.store, operation: id, path: filepath.Join(root, c.store.String(), entry.Name()), modified: info.ModTime(), detached: detached})
	}
	return out, nil
}
