// Package unsubscribe serves the RFC 8058 one-click unsubscribe URL of review emails
// (storefront-api.openapi.yaml "/__merqa/unsubscribe/{kind}/{token}", notifications.md "One-click
// unsubscribe").
package unsubscribe

import (
	"context"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"tabcommerce.io/domain/notifications"
	"tabcommerce.io/storefront/internal/modules/unsubscribe"
)

// Service records a one-click POST whose URL the platform issued, before the answer.
type Service interface {
	Accept(ctx context.Context, host, kind, token string) (unsubscribe.Outcome, error)
	Check(ctx context.Context) error
}

// Path is the route pattern; the request log records it, never the token.
const Path = notifications.UnsubscribePath + "{kind}/{token}"

// maxBody bounds the POST body: RFC 8058's body is one short field.
const maxBody = 4096

const answer = "You are unsubscribed.\n"

// pages: the existing page of each one-click kind (review emails only).
var pages = map[string]string{
	notifications.UnsubscribeReviews: "/reviews/#unsubscribe=",
}

func Register(r chi.Router, s Service, logger *slog.Logger) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	r.Post(Path, func(w http.ResponseWriter, r *http.Request) {
		plain(w)
		kind, token := chi.URLParam(r, "kind"), chi.URLParam(r, "token")
		if _, ok := pages[kind]; !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("Not found.\n"))
			return
		}
		if !oneClickBody(w, r) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("Send List-Unsubscribe=One-Click to unsubscribe.\n"))
			return
		}
		// No cookie, session, Origin or challenge is read: mailbox providers post cross-site and without context
		// (RFC 8058 3.2). 200 only after the request is committed; a URL the platform did not issue is 404 (it
		// can never be recorded, and only the platform's keys decide it, so it tells nothing about recipients);
		// a request that cannot be recorded now is 503, so the provider retries.
		outcome, err := s.Accept(r.Context(), r.Host, kind, token)
		if err != nil {
			// Never the token or host: the kind and the reason class are enough to see the failure.
			logger.Error("one-click unsubscribe not recorded", "kind", kind, "reason", reason(err))
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("Try again in a minute.\n"))
			return
		}
		if outcome == unsubscribe.NotIssued {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("This unsubscribe link is not valid.\n"))
			return
		}
		_, _ = w.Write([]byte(answer))
	})
	// A person opening the same URL: never a state change (link scanners fetch every URL), only the
	// existing page, which asks before it unsubscribes.
	page := func(w http.ResponseWriter, r *http.Request) {
		plain(w)
		kind, token := chi.URLParam(r, "kind"), chi.URLParam(r, "token")
		target, ok := pages[kind]
		if !ok || !notifications.ValidReviewToken(token) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("Not found.\n"))
			return
		}
		w.Header().Set("Location", target+token)
		w.WriteHeader(http.StatusSeeOther)
	}
	r.Get(Path, page)
	// HEAD is a GET without a body: the same redirect, never the storefront's page renderer.
	r.Head(Path, page)
	// Whether one-click requests can be recorded (Jobs' keys published): checked on the central origin after a
	// release (Edge refuses this path on store hosts); the storefront itself keeps serving either way.
	r.Get(HealthPath, func(w http.ResponseWriter, r *http.Request) {
		plain(w)
		if err := s.Check(r.Context()); err != nil {
			// A known reason only, never the error's text.
			w.WriteHeader(http.StatusServiceUnavailable)
			if errors.Is(err, unsubscribe.ErrUnavailable) {
				_, _ = w.Write([]byte("keys_missing\n"))
			} else {
				_, _ = w.Write([]byte("database\n"))
			}
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
}

// HealthPath answers whether one-click unsubscribes can be recorded.
const HealthPath = "/healthz/oneclick"

func reason(err error) string {
	switch {
	case errors.Is(err, unsubscribe.ErrFull):
		return "store_cap"
	case errors.Is(err, unsubscribe.ErrUnavailable):
		return "unavailable"
	}
	return "database"
}

func plain(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex")
}

// oneClickBody reports a body of exactly one List-Unsubscribe=One-Click field among at most a few
// others, urlencoded or multipart, within maxBody. The query string never counts.
func oneClickBody(w http.ResponseWriter, r *http.Request) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	var values []string
	switch media {
	case "application/x-www-form-urlencoded":
		if r.ParseForm() != nil {
			return false
		}
		values = r.PostForm["List-Unsubscribe"]
	case "multipart/form-data":
		if r.ParseMultipartForm(maxBody) != nil || r.MultipartForm == nil || len(r.MultipartForm.File) > 0 {
			return false
		}
		values = r.MultipartForm.Value["List-Unsubscribe"]
	default:
		return false
	}
	// A sender that ends the body with a line break still means One-Click.
	return len(values) == 1 && strings.TrimRight(values[0], "\r\n") == "One-Click"
}
