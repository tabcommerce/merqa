// Package starter embeds Project W's default universal starter theme ("Base").
// It is written from scratch for Project W with composable Theme Blocks and
// Static Blocks and is not derived from any third-party Theme Store theme
// (PRD FR-03). API installs it into a store's theme library.
package starter

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"sort"
	"strings"
	"sync"
)

//go:embed all:theme
var files embed.FS

// LocaleFiles provides read-only access to the bundled translations without
// loading unrelated theme assets or relying on the store's installed theme.
func LocaleFiles() (fs.FS, error) {
	return fs.Sub(files, "theme/locales")
}

// Files returns every starter file keyed by theme path ("layout/theme.liquid").
func Files() (map[string][]byte, error) {
	root, err := fs.Sub(files, "theme")
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	err = fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := fs.ReadFile(root, p)
		if err != nil {
			return err
		}
		out[p] = body
		return nil
	})
	return out, err
}

// Paths lists the starter's theme paths in sorted order.
func Paths() ([]string, error) {
	all, err := Files()
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(all))
	for p := range all {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths, nil
}

// Name is the starter theme's display name in the theme library.
const Name = "Base"

// Version labels this starter build's release (architecture §4.2). It is for
// display only: a release is identified by the digest of its files, so an
// unbumped version cannot make two different file sets look the same.
const Version = "2.21.3"

//go:embed releases.json
var releases []byte

// The release test verifies the last entry against every embedded file.
var currentDigest = sync.OnceValue(func() []byte {
	var history []struct{ Version, Digest string }
	if err := json.Unmarshal(releases, &history); err != nil || len(history) == 0 || history[len(history)-1].Version != Version {
		panic("invalid Starter release history")
	}
	digest, err := hex.DecodeString(history[len(history)-1].Digest)
	if err != nil || len(digest) != sha256.Size {
		panic("invalid Starter release digest")
	}
	return digest
})

// CurrentDigest returns the recorded release identity without reading theme files.
func CurrentDigest() []byte { return append([]byte(nil), currentDigest()...) }

// Digest identifies a theme file set (architecture §4.2): the sha256 of its
// sorted (path, sha256) list. Hashes are fixed-length and paths hold no NUL,
// so it is unambiguous. A starter release is keyed by it.
func Digest(files map[string][]byte) []byte {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, p := range paths {
		sum := sha256.Sum256(files[p])
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write(sum[:])
	}
	return h.Sum(nil)
}

// LocaleFile reads a bundled translation file for platform-rendered pages when
// the published theme predates their translation keys.
func LocaleFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) || strings.Contains(name, "/") {
		return nil, fs.ErrNotExist
	}
	return files.ReadFile("theme/locales/" + name + ".json")
}

// WithdrawalTemplate returns the stock declaration page for existing themes and locked storefronts.
func WithdrawalTemplate() ([]byte, error) { return files.ReadFile("theme/templates/withdrawal.liquid") }
