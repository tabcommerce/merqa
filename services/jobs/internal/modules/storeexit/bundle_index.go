package storeexit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/google/uuid"

	"tabcommerce.io/platform/exportzip"
)

// Only the fixed table inventory stays in the root. A single ordered stream
// covers both portable volumes and any additional instance-only volumes.
func (m *bundleManifest) writeIndex(dir string) error {
	groups := make([][]bundleFile, 0, len(m.Members)+len(m.Instance))
	for _, list := range [][]bundleMember{m.Members, m.Instance} {
		for i := range list {
			groups = append(groups, list[i].Parts)
			list[i].Parts = nil
		}
	}
	index, err := exportzip.WriteIndex(groups, m.Media, func(name string, b []byte) error {
		return os.WriteFile(filepath.Join(dir, name), b, 0600)
	})
	if err != nil {
		return err
	}
	m.Index, m.Media, m.FormatVersion = index, nil, exportzip.IndexedVersion
	return nil
}

func (m *bundleManifest) expandIndex(root *os.Root) error {
	if m.Index == nil || m.Media != nil {
		return ErrInvalidBundle
	}
	members := make([]*bundleMember, 0, len(m.Members)+len(m.Instance))
	for _, list := range [][]bundleMember{m.Members, m.Instance} {
		for i := range list {
			if list[i].Parts != nil || list[i].Bytes <= 0 {
				return ErrInvalidBundle
			}
			members = append(members, &list[i])
		}
	}
	n := 0
	var offset int64
	err := m.Index.Walk(func(name, _ string) ([]byte, error) {
		f, e := regularFile(root, name)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		return io.ReadAll(io.LimitReader(f, exportzip.PageBytes+1))
	}, func(part exportzip.Part) error {
		if n >= len(members) {
			return ErrInvalidBundle
		}
		member := members[n]
		if part.Name != partName(member.Name, len(member.Parts)) || part.Bytes != min(m.PartBytes, member.Bytes-offset) {
			return ErrInvalidBundle
		}
		member.Parts = append(member.Parts, part)
		offset += part.Bytes
		if offset == member.Bytes {
			n++
			offset = 0
		}
		return nil
	}, func(_ int, media MediaFile) error {
		if !media.Valid(m.Store) {
			return ErrInvalidBundle
		}
		m.Media = append(m.Media, media)
		return nil
	})
	if err != nil || n != len(members) {
		return errors.Join(ErrInvalidBundle, err)
	}
	return nil
}

// BundleMedia authenticates the directory's root receipt and index chain
// before the instance exporter begins reading any library objects.
func BundleMedia(b Bundle, store uuid.UUID) ([]MediaFile, error) {
	root, err := os.OpenRoot(b.Directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	m, err := readManifest(root, store, b.ManifestSHA256)
	return m.Media, err
}

// The portable download uses flat 8 MiB parts. The instance ZIP stages
// media under library/<ordinal>. Never mix the two layouts.
func libraryLayout(root *os.Root, m bundleManifest, full bool) (bool, int, error) {
	if len(m.Media) == 0 {
		return false, 0, nil
	}
	info, err := root.Lstat("library")
	if err == nil {
		if !info.IsDir() {
			return false, 0, ErrInvalidBundle
		}
		dir, e := root.Open("library")
		if e != nil {
			return false, 0, e
		}
		defer dir.Close()
		names, e := dir.Readdirnames(len(m.Media) + 1)
		if (e != nil && e != io.EOF) || len(names) != len(m.Media) {
			return false, 0, ErrInvalidBundle
		}
		return false, 1, nil
	}
	if full || !errors.Is(err, os.ErrNotExist) {
		return false, 0, ErrInvalidBundle
	}
	count := 0
	for _, item := range m.Media {
		if !item.Valid(m.Store) {
			return false, 0, ErrInvalidBundle
		}
		count += int((item.Size + partBytes - 1) / partBytes)
	}
	return true, count, nil
}

func restoreLibraryItem(ctx context.Context, root *os.Root, dest string, flat bool, index int, item MediaFile) error {
	out, err := os.OpenFile(filepath.Join(dest, "library", fmt.Sprint(index)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	h := sha256.New()
	for part, remaining := 0, item.Size; remaining > 0; part++ {
		if err = ctx.Err(); err != nil {
			return err
		}
		name, size := filepath.Join("library", fmt.Sprint(index)), remaining
		if flat {
			name, size = libraryPartName(index, part), min(remaining, partBytes)
		}
		f, e := regularFile(root, name)
		if e != nil {
			return errors.Join(ErrInvalidBundle, e)
		}
		n, e := io.Copy(io.MultiWriter(out, h), io.LimitReader(f, size+1))
		if e = errors.Join(e, f.Close()); e != nil {
			return e
		}
		if n != size {
			return ErrInvalidBundle
		}
		remaining -= n
	}
	if hex.EncodeToString(h.Sum(nil)) != item.SHA256 {
		return ErrInvalidBundle
	}
	return out.Close()
}
