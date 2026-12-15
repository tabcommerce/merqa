package themeproto

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"strings"
)

type Snapshot struct {
	Files            map[string][]byte
	Paths            []string
	Assets, FileURLs map[string]string
}

func Freeze(ctx context.Context, reader Reader, paths []string) (Snapshot, error) {
	req := Snapshot{Files: map[string][]byte{}, Assets: map[string]string{}, FileURLs: map[string]string{}}
	if paths == nil {
		for _, prefix := range []string{"layout", "templates", "templates/customers", "sections", "snippets", "blocks", "assets", "config", "locales"} {
			list, err := reader.ListFiles(ctx, prefix)
			if err != nil {
				return req, err
			}
			paths = append(paths, list...)
			if len(paths) > MaxFiles*2 {
				return req, fmt.Errorf("worker snapshot exceeds file limit")
			}
		}
	}
	seen := map[string]bool{}
	total := 0
	for _, p := range paths {
		if seen[p] {
			continue
		}
		seen[p] = true
		req.Paths = append(req.Paths, p)
		if len(req.Paths) > MaxFiles {
			return req, fmt.Errorf("worker snapshot exceeds file limit")
		}
		if ValidatePath(p) != nil {
			continue
		} // validation reports invalid paths without reading them.
		if IsAsset(p) {
			name := strings.TrimPrefix(p, "assets/")
			req.Assets[name] = reader.AssetURL(ctx, name)
			req.FileURLs[name] = reader.FileURL(ctx, name)
			req.Assets[p] = reader.AssetURL(ctx, p)
			req.FileURLs[p] = reader.FileURL(ctx, p)
			continue
		}
		body, err := reader.GetThemeFile(ctx, p)
		if err != nil {
			return req, err
		}
		if len(body) > MaxFileBytes {
			return req, fmt.Errorf("worker file exceeds budget: %s", p)
		}
		total += len(body)
		if total > 64<<20 {
			return req, fmt.Errorf("worker snapshot exceeds byte limit")
		}
		req.Files[p] = bytes.Clone(body)
	}
	sort.Strings(req.Paths)

	return req, nil
}

// Key names the theme a request carries by its content, so a worker
// that kept one is only ever asked for that exact theme.
// The worker client caches this digest alongside immutable reader contents.
func (req Snapshot) Key() string {
	h := sha256.New()
	var size [8]byte
	count := func(n int) { binary.BigEndian.PutUint64(size[:], uint64(n)); h.Write(size[:]) }
	text := func(s string) { count(len(s)); io.WriteString(h, s) }
	count(len(req.Paths))
	for _, p := range req.Paths {
		text(p)
	}
	names := make([]string, 0, len(req.Files))
	for name := range req.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	count(len(names))
	for _, name := range names {
		text(name)
		count(len(req.Files[name]))
		h.Write(req.Files[name])
	}
	for _, urls := range []map[string]string{req.Assets, req.FileURLs} {
		names = names[:0]
		for name := range urls {
			names = append(names, name)
		}
		sort.Strings(names)
		count(len(names))
		for _, name := range names {
			text(name)
			text(urls[name])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
