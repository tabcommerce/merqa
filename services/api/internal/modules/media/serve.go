package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

// AdminFiles serves GET and HEAD /media/{sha256}/{filename} on the Admin host: the address a
// local-volume upload is stored under (storeBlob). The storefront serves the same file to shoppers
// behind its password; the Admin serves it to its signed-in members, so a closed store's owner
// still sees what they uploaded. signedIn decides membership from the request's context.
//
// The response is sandboxed and never sniffed, like the storefront's: an uploaded file cannot run
// as a document on the Admin's origin.
func (l *Library) AdminFiles(signedIn func(context.Context) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			h.Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		if !signedIn(r.Context()) {
			h.Set("Cache-Control", "no-store")
			http.Error(w, "sign in first", http.StatusUnauthorized)
			return
		}
		hash, name, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/media/"), "/")
		digest, err := hex.DecodeString(hash)
		if !ok || err != nil || len(digest) != sha256.Size || hash != strings.ToLower(hash) || name == "" || strings.Contains(name, "/") || l.DB == nil {
			h.Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		file, err := sqlc.New(l.DB).NativeMediaFile(r.Context(), sqlc.NativeMediaFileParams{Sha256: digest, Filename: name})
		if err == nil {
			var body io.ReadCloser
			var size int64
			body, size, err = l.open(r.Context(), file.StorageKey, hash, name)
			if err == nil {
				defer body.Close()
				if size != file.SizeBytes {
					err = errors.New("stored media size differs from its record")
				}
			}
			if err == nil {
				serveMedia(w, r, file.MimeType, hash, size, body)
				return
			}
		}
		h.Set("Cache-Control", "no-store")
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, os.ErrNotExist) || errors.Is(err, assetstore.ErrObjectMissing) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "Media unavailable", http.StatusServiceUnavailable)
	})
}

// open reads a file stored under the local media volume, or the deployment's object store when the
// volume no longer holds it. The key must be the one storeBlob gives this address.
func (l *Library) open(ctx context.Context, key, hash, name string) (io.ReadCloser, int64, error) {
	rel, ok := strings.CutPrefix(key, "media/")
	store, rest, _ := strings.Cut(rel, "/")
	if !ok || !filepath.IsLocal(rel) || store == "" || rest != hash+"/"+name {
		return nil, 0, os.ErrNotExist
	}
	var f *os.File
	err := os.ErrNotExist
	if l.Root != "" {
		f, err = os.OpenInRoot(l.Root, rel)
	}
	if errors.Is(err, os.ErrNotExist) && l.Objects != nil && l.Objects.Endpoint != "" {
		return l.Objects.Open(ctx, key)
	}
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

func serveMedia(w http.ResponseWriter, r *http.Request, mime, hash string, size int64, body io.Reader) {
	h := w.Header()
	h.Set("Content-Type", mime)
	if mime == "application/pdf" {
		h.Set("Content-Disposition", "attachment")
	}
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	// Only members may read it here, so no shared cache keeps it; the address is immutable.
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	tag := "\"" + hash + "\""
	h.Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Length", strconv.FormatInt(size, 10))
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, body)
	}
}
