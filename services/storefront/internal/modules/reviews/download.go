package reviews

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/assetstore"
)

var ErrMediaNotVisible = errors.New("review media is not visible")

// UGCDownload is mounted only on the dedicated UGC host, without platform cookies.
// Lookup must resolve the current source, product visibility and moderation in
// one read snapshot; a Range or conditional request does not bypass it.
type UGCDownload struct {
	Host    string
	Private assetstore.R2
	Lookup  func(context.Context, uuid.UUID, int64) (model.ValidatedMedia, error)
}

func (d UGCDownload) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	path, ok := strings.CutPrefix(r.URL.EscapedPath(), "/reviews/")
	s, idText, hasID := strings.Cut(path, "/")
	store, err := uuid.Parse(s)
	id, numErr := strconv.ParseInt(idText, 10, 64)
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || d.Host == "" || !strings.EqualFold(strings.TrimSuffix((&url.URL{Host: r.Host}).Hostname(), "."), d.Host) || !ok || !hasID || err != nil || store == uuid.Nil || numErr != nil || id < 1 || d.Lookup == nil {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	obj, err := d.Lookup(ctx, store, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	key, err := obj.ValidatedKey(obj.SHA256)
	if err != nil || obj.StoreID != store || key != obj.Key || obj.Size < 1 || obj.Size > model.MediaByteLimit(obj.MIME) {
		http.NotFound(w, r)
		return
	}
	reader, size, err := d.Private.Open(ctx, key)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer reader.Close()
	if size >= 0 && size != obj.Size {
		http.Error(w, "media unavailable", 502)
		return
	}
	body, err := io.ReadAll(io.LimitReader(reader, obj.Size+1))
	if err != nil || int64(len(body)) != obj.Size || sha256.Sum256(body) != obj.SHA256 {
		http.Error(w, "media unavailable", 502)
		return
	}
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Content-Type", obj.MIME)
	http.ServeContent(noStoreDownload{w}, r, "", time.Time{}, bytes.NewReader(body))
}

// ServeContent strips Cache-Control on errors, including a 416 carrying the
// private object's size. Restore the policy before that response leaves the origin.
type noStoreDownload struct{ http.ResponseWriter }

func (w noStoreDownload) WriteHeader(code int) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.ResponseWriter.WriteHeader(code)
}
