// Package media serves immutable merchant uploads published in the storefront catalog.
package media

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

func Handler(db *pgxpool.Pool, assets string, objects *assetstore.R2) http.Handler {
	q := sqlc.New(db)
	mux := http.NewServeMux()
	serve := func(w http.ResponseWriter, r *http.Request) {
		hash := r.PathValue("hash")
		digest, err := hex.DecodeString(hash)
		if err != nil || len(digest) != sha256.Size {
			http.NotFound(w, r)
			return
		}
		name := r.PathValue("name")
		store := r.PathValue("store")
		if store != "" {
			if encoded, ok := strings.CutPrefix(name, "encoded-"); ok {
				decoded, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
				if err != nil {
					http.NotFound(w, r)
					return
				}
				name = string(decoded)
			}
		}
		file, err := q.PublicMediaFile(r.Context(), sqlc.PublicMediaFileParams{Sha256: digest, Filename: name})
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Media unavailable", 503)
			return
		}
		key, ok := strings.CutPrefix(file.StorageKey, "media/")
		if !ok || !filepath.IsLocal(key) || store != "" && file.StorageKey != "media/"+store+"/"+hash+"/"+r.PathValue("name") {
			http.NotFound(w, r)
			return
		}
		body, size, err := open(r.Context(), assets, objects, file.StorageKey, key, store != "")
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, assetstore.ErrObjectMissing) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Media unavailable", 503)
			return
		}
		defer body.Close()
		if size != file.SizeBytes {
			http.Error(w, "Media unavailable", 503)
			return
		}
		h := w.Header()
		h.Set("Content-Type", file.MimeType)
		if file.MimeType == "application/pdf" {
			h.Set("Content-Disposition", "attachment")
		}
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
		tag := "\"" + hex.EncodeToString(digest) + "\""
		h.Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(304)
			return
		}
		h.Set("Content-Length", strconv.FormatInt(size, 10))
		if r.Method != "HEAD" {
			_, _ = io.Copy(w, body)
		}
	}
	mux.HandleFunc("GET /media/{hash}/{name}", serve)
	if objects != nil && objects.Endpoint != "" {
		mux.HandleFunc("GET /media/{store}/{hash}/{name}", serve)
	}
	return mux
}

func open(ctx context.Context, assets string, objects *assetstore.R2, storageKey, relative string, objectPath bool) (io.ReadCloser, int64, error) {
	if objectPath {
		return objects.Open(ctx, storageKey)
	}
	var f *os.File
	var err error = os.ErrNotExist
	if assets != "" {
		f, err = os.OpenInRoot(filepath.Join(assets, "media"), relative)
	}
	if errors.Is(err, os.ErrNotExist) && objects != nil && objects.Endpoint != "" {
		return objects.Open(ctx, storageKey)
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
