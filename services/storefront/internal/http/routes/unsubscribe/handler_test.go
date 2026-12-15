package unsubscribe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"tabcommerce.io/storefront/internal/modules/unsubscribe"
)

type accepted struct{ host, kind, token string }

// recorder records what reaches the service and answers as told: issued segments are Recorded, every other
// one NotIssued.
type recorder struct {
	calls  []accepted
	issued map[string]bool
	fail   error
	check  error
}

func (r *recorder) Accept(_ context.Context, host, kind, token string) (unsubscribe.Outcome, error) {
	r.calls = append(r.calls, accepted{host, kind, token})
	if r.fail != nil {
		return 0, r.fail
	}
	if r.issued[token] {
		return unsubscribe.Recorded, nil
	}
	return unsubscribe.NotIssued, nil
}

func (r *recorder) Check(context.Context) error { return r.check }

func serve(t *testing.T, s Service, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	Register(r, s, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func oneClick(path string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "https://shop.example"+path, strings.NewReader("List-Unsubscribe=One-Click"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "203.0.113.9:4711"
	req.Header.Set("User-Agent", "GoogleOneClick/1.0")
	return req
}

// storefront-api.openapi.yaml "/__merqa/unsubscribe/{kind}/{token}": the behaviour table.
func TestOneClickEndpoint(t *testing.T) {
	review := "AbCdEfGhIjKlMnOpQrStUv_-0123456789"
	hex := strings.Repeat("ab", 32)
	other := "ZyXwVuTsRqPoNmLkJiHg_-9876543210"
	const answer = "You are unsubscribed.\n"
	issued := map[string]bool{review: true, other: true}

	t.Run("a recorded request is 200, without cookies or Origin; a repeat too", func(t *testing.T) {
		rec := &recorder{issued: issued}
		for _, path := range []string{"/__merqa/unsubscribe/reviews/" + review, "/__merqa/unsubscribe/reviews/" + review, "/__merqa/unsubscribe/reviews/" + other} {
			req := oneClick(path)
			req.Header.Set("Cookie", "__Host-merqa_storefront_access=x; merqa_session=y")
			req.Header.Set("Origin", "https://mail.google.com")
			req.Header.Set("Sec-Fetch-Site", "cross-site")
			w := serve(t, rec, req)
			if w.Code != http.StatusOK || w.Body.String() != answer || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Location") != "" {
				t.Fatalf("%s: %d %q %v", path, w.Code, w.Body.String(), w.Header())
			}
		}
		if len(rec.calls) != 3 || rec.calls[0].host != "shop.example" || rec.calls[0].kind != "reviews" || rec.calls[2].token != other {
			t.Fatalf("accepted = %+v", rec.calls)
		}
	})

	t.Run("a URL the platform did not issue is 404, never 200", func(t *testing.T) {
		rec := &recorder{issued: issued}
		for _, path := range []string{"/__merqa/unsubscribe/reviews/short", "/__merqa/unsubscribe/reviews/NotIssuedButWellFormed_0123", "/__merqa/unsubscribe/newsletter/" + hex, "/__merqa/unsubscribe/newsletter/" + hex + "." + strings.Repeat("X", 22)} {
			if w := serve(t, rec, oneClick(path)); w.Code != http.StatusNotFound || w.Body.String() == answer {
				t.Fatalf("%s: %d %q", path, w.Code, w.Body.String())
			}
		}
	})

	t.Run("multipart body and a trailing line break", func(t *testing.T) {
		rec := &recorder{issued: issued}
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("List-Unsubscribe", "One-Click")
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "https://shop.example/__merqa/unsubscribe/reviews/"+review, &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if w := serve(t, rec, req); w.Code != http.StatusOK {
			t.Fatalf("multipart: %d", w.Code)
		}
		for _, b := range []string{"List-Unsubscribe=One-Click\r\n", "List-Unsubscribe=One-Click\n"} {
			req := oneClick("/__merqa/unsubscribe/reviews/" + review)
			req.Body = io.NopCloser(strings.NewReader(b))
			if w := serve(t, rec, req); w.Code != http.StatusOK {
				t.Fatalf("%q: %d", b, w.Code)
			}
		}
	})

	t.Run("nothing recorded is a 503, never a 200", func(t *testing.T) {
		for _, err := range []error{errors.New("insert failed"), unsubscribe.ErrFull, unsubscribe.ErrUnavailable} {
			w := serve(t, &recorder{fail: err}, oneClick("/__merqa/unsubscribe/reviews/"+review))
			if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || w.Body.String() == answer || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%v: %d %q %v", err, w.Code, w.Body.String(), w.Header())
			}
		}
	})

	t.Run("POST without the one-click body changes nothing", func(t *testing.T) {
		rec := &recorder{issued: issued}
		for name, req := range map[string]*http.Request{
			"empty": func() *http.Request {
				r := oneClick("/__merqa/unsubscribe/reviews/" + review)
				r.Body = io.NopCloser(strings.NewReader(""))
				return r
			}(),
			"other": func() *http.Request {
				r := oneClick("/__merqa/unsubscribe/reviews/" + review)
				r.Body = io.NopCloser(strings.NewReader("List-Unsubscribe=Yes"))
				return r
			}(),
			"json": func() *http.Request {
				r := oneClick("/__merqa/unsubscribe/reviews/" + review)
				r.Header.Set("Content-Type", "application/json")
				return r
			}(),
			"oversize": func() *http.Request {
				r := oneClick("/__merqa/unsubscribe/reviews/" + review)
				r.Body = io.NopCloser(strings.NewReader("List-Unsubscribe=One-Click&pad=" + strings.Repeat("x", 5000)))
				return r
			}(),
			"twice": func() *http.Request {
				r := oneClick("/__merqa/unsubscribe/reviews/" + review)
				r.Body = io.NopCloser(strings.NewReader("List-Unsubscribe=One-Click&List-Unsubscribe=No"))
				return r
			}(),
			"in query": func() *http.Request {
				r := oneClick("/__merqa/unsubscribe/reviews/" + review + "?List-Unsubscribe=One-Click")
				r.Body = io.NopCloser(strings.NewReader(""))
				return r
			}(),
		} {
			if w := serve(t, rec, req); w.Code != http.StatusBadRequest || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s: %d", name, w.Code)
			}
		}
		if len(rec.calls) != 0 {
			t.Fatalf("accepted = %+v", rec.calls)
		}
	})

	t.Run("GET and HEAD only redirect to the existing page", func(t *testing.T) {
		rec := &recorder{issued: issued}
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			for path, location := range map[string]string{
				"/__merqa/unsubscribe/reviews/" + review: "/reviews/#unsubscribe=" + review,
			} {
				w := serve(t, rec, httptest.NewRequest(method, "https://shop.example"+path, nil))
				if w.Code != http.StatusSeeOther || w.Header().Get("Location") != location || w.Header().Get("Referrer-Policy") != "no-referrer" {
					t.Fatalf("%s %s: %d %v", method, path, w.Code, w.Header())
				}
			}
		}
		for _, path := range []string{"/__merqa/unsubscribe/reviews/short", "/__merqa/unsubscribe/newsletter/" + hex, "/__merqa/unsubscribe/newsletter/" + hex + "." + strings.Repeat("T", 22), "/__merqa/unsubscribe/orders/" + hex} {
			if w := serve(t, rec, httptest.NewRequest(http.MethodGet, "https://shop.example"+path, nil)); w.Code != http.StatusNotFound {
				t.Fatalf("%s: %d", path, w.Code)
			}
		}
		if len(rec.calls) != 0 {
			t.Fatalf("a GET reached the service: %+v", rec.calls)
		}
	})

	t.Run("unknown kind and other methods", func(t *testing.T) {
		rec := &recorder{issued: issued}
		if w := serve(t, rec, oneClick("/__merqa/unsubscribe/orders/"+hex)); w.Code != http.StatusNotFound {
			t.Fatalf("unknown kind: %d", w.Code)
		}
		req := oneClick("/__merqa/unsubscribe/reviews/" + review)
		req.Method = http.MethodPut
		if w := serve(t, rec, req); w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("PUT: %d", w.Code)
		}
		if len(rec.calls) != 0 {
			t.Fatalf("accepted = %+v", rec.calls)
		}
	})

	t.Run("health", func(t *testing.T) {
		if w := serve(t, &recorder{}, httptest.NewRequest(http.MethodGet, "https://origin.example"+HealthPath, nil)); w.Code != http.StatusOK {
			t.Fatalf("healthy: %d", w.Code)
		}
		for err, want := range map[error]string{
			fmt.Errorf("%w: Jobs has published no sealing key", unsubscribe.ErrUnavailable): "keys_missing\n",
			errors.New("dial tcp 10.0.0.5:5432: connection refused"):                        "database\n",
		} {
			w := serve(t, &recorder{check: err}, httptest.NewRequest(http.MethodGet, "https://origin.example"+HealthPath, nil))
			if w.Code != http.StatusServiceUnavailable || w.Body.String() != want {
				t.Fatalf("%v: %d %q (only a known reason, never the error's text)", err, w.Code, w.Body.String())
			}
		}
	})
}
