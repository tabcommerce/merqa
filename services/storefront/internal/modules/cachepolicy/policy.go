// Package cachepolicy applies store and shopper privacy immediately before
// response headers commit, including implicit writes and redirects.
package cachepolicy

import (
	"context"
	"net/http"
	"strings"
)

type writer struct {
	http.ResponseWriter
	ctx       context.Context
	private   bool
	backlog   func(context.Context) (bool, error)
	committed bool
}

func Wrap(w http.ResponseWriter, r *http.Request, protected bool, backlog func(context.Context) (bool, error)) http.ResponseWriter {
	private := protected || len(r.Header.Values("Cookie")) > 0 || r.Header.Get("Authorization") != "" || r.Header.Get("Cart-Token") != ""
	for _, segment := range strings.Split(r.URL.Path, "/") {
		switch segment {
		case "account", "cart", "checkout", "password":
			private = true
		}
	}
	if private {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	return &writer{ResponseWriter: w, ctx: r.Context(), private: private, backlog: backlog}
}

func (w *writer) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *writer) WriteHeader(status int) {
	if w.committed {
		return
	}
	w.committed = true
	h := w.Header()
	policy := h.Get("Cache-Control")
	switch {
	case status == http.StatusNoContent && policy == "no-store":
		// Bodyless beacons already prohibit storage. Preserve their wire contract.
		h.Del("Cache-Tag")
	case w.private || policy == "" || len(h.Values("Set-Cookie")) > 0:
		h.Set("Cache-Control", "private, no-store")
		h.Del("Cache-Tag")
	case strings.HasPrefix(policy, "public"):
		if w.backlog != nil {
			bypass, err := w.backlog(w.ctx)
			if err != nil || bypass {
				h.Set("Cache-Control", "public, max-age=0, s-maxage=0, must-revalidate")
				break
			}
		}
		if policy == "public, max-age=0, s-maxage=3600" {
			h.Set("Cache-Control", policy+", stale-while-revalidate=60")
		}
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *writer) Write(b []byte) (int, error) {
	if !w.committed {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

// Flush keeps streaming handlers on the same header-commit path.
func (w *writer) Flush() { _ = w.FlushError() }

// ResponseController follows Unwrap through the server's policy wrappers
// and returns write failures to streaming handlers.
func (w *writer) FlushError() error {
	if !w.committed {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}
