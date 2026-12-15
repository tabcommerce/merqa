package feeds

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/productfeed"
	platformhttp "tabcommerce.io/platform/http"
)

// Dispatch the entire dedicated host before mounting Admin, Ops, health and session middleware.
func (s *Service) Host(logger *slog.Logger) func(http.Handler) http.Handler {
	origin, _ := url.Parse(s.Origin)
	return func(other http.Handler) http.Handler {
		feed := platformhttp.RequestLog(logger)(http.HandlerFunc(s.serve))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host := (&url.URL{Host: r.Host}).Hostname()
			if (!s.SharedHost || strings.HasPrefix(r.URL.Path, "/f/")) && origin != nil && origin.Hostname() != "" && strings.EqualFold(strings.TrimSuffix(host, "."), origin.Hostname()) {
				feed.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/f/") {
				if s.Origin == "" && s.Q != nil {
					store, err := s.Q.GetFeedStore(r.Context())
					if err == nil && store.Host != "" && strings.EqualFold(strings.TrimSuffix(host, "."), store.Host) {
						feed.ServeHTTP(w, r)
						return
					}
				}
				http.NotFound(w, r)
				return
			}
			other.ServeHTTP(w, r)
		})
	}
}

func (s *Service) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-cache")
	p := strings.Split(r.URL.Path, "/")
	if len(p) != 4 || p[1] != "f" || len(p[2]) != 43 || r.Method != "GET" && r.Method != "HEAD" {
		http.NotFound(w, r)
		return
	}
	token, err := base64.RawURLEncoding.Strict().DecodeString(p[2])
	if err != nil || len(token) != 32 {
		http.NotFound(w, r)
		return
	}
	hash := sha256.Sum256(token)
	query := sqlc.ResolveFeedTokenParams{TokenHash: hash[:], MultiMarket: s.MultiMarket}
	row, err := s.Q.ResolveFeedToken(r.Context(), query)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && p[3] != name(row.Destination, row.MarketID, row.Language) {
		http.NotFound(w, r)
		return
	}
	unavailable := func() { w.Header().Set("Retry-After", "3600"); http.Error(w, "Feed temporarily unavailable", 503) }
	if err != nil || !row.Available || row.FileHash == "" || row.FileSize < 1 || row.FileSize > productfeed.MaxFileBytes || !row.ValidatedAt.Valid || !productfeed.Fresh(row.ValidatedAt.Time, time.Now()) || !row.GeneratedAt.Valid {
		unavailable()
		return
	}
	body, size, err := s.Objects.OpenFeed(r.Context(), row.ObjectID, row.FileHash)
	if err != nil {
		unavailable()
		return
	}
	defer body.Close()
	if size != row.FileSize {
		unavailable()
		return
	}
	query.OpenedObject, query.OpenedHash, query.OpenedSize, query.Fetcher = row.ObjectID, row.FileHash, size, fetcher(r.UserAgent())
	// Opening a private object can take time. A retired source or changed
	// publication must not authorize the opened bytes or a conditional hit.
	if _, err := s.Q.ResolveFeedToken(r.Context(), query); err != nil {
		unavailable()
		return
	}
	tag := `W/"` + row.FileHash + `"`
	w.Header().Set("ETag", tag)
	w.Header().Set("Vary", "Accept-Encoding")
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	for _, candidate := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || strings.TrimPrefix(candidate, "W/") == strings.TrimPrefix(tag, "W/") {
			w.WriteHeader(304)
			return
		}
	}
	if allowsGzip(r.Header.Get("Accept-Encoding")) {
		w.Header().Set("Content-Encoding", "gzip")
		if r.Method == "HEAD" {
			return
		}
		gz := gzip.NewWriter(w)
		if _, err = io.Copy(gz, body); err != nil {
			panic(http.ErrAbortHandler)
		}
		if err = gz.Close(); err != nil {
			panic(http.ErrAbortHandler)
		}
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	if r.Method != "HEAD" {
		if _, err = io.Copy(w, body); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

func allowsGzip(header string) bool {
	for _, part := range strings.Split(strings.ToLower(header), ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.TrimSpace(coding) != "gzip" {
			continue
		}
		if params == "" {
			return true
		}
		q, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(params), "q="), 64)
		return err == nil && q > 0 && q <= 1
	}
	return false
}
func fetcher(agent string) string {
	a := strings.ToLower(agent)
	for _, match := range []struct{ pattern, name string }{{"google", "google"}, {"facebook", "meta"}, {"meta-external", "meta"}, {"pinterest", "pinterest"}, {"bingbot", "microsoft"}, {"msnbot", "microsoft"}, {"tiktok", "tiktok"}, {"bytespider", "tiktok"}} {
		if strings.Contains(a, match.pattern) {
			return match.name
		}
	}
	return "other"
}
