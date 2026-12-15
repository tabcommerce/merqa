package reviews

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/storefront/internal/modules/reviews"
	"tabcommerce.io/storefront/internal/modules/sites"
)

const uploadBody = `{"order_number":"1001","product_id":2,"name":"a.jpg","mime_type":"image/jpeg","bytes":"AA==","idempotency_key":"abcdefghijklmnop"}`

type watchedBody struct {
	io.Reader
	read *atomic.Bool
}

func (b watchedBody) Read(p []byte) (int, error) {
	b.read.Store(true)
	return b.Reader.Read(p)
}

func TestUploadOverCapacityRefusedBeforeBody(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	svc := reviews.New(reviews.Deps{Host: func(context.Context, string) (uuid.UUID, error) {
		entered <- struct{}{}
		<-release
		return uuid.Nil, sites.ErrUnknownHost
	}})
	r := chi.NewRouter()
	registerReviews(r, svc, slog.New(slog.NewTextHandler(io.Discard, nil)), false, "", nil, 1)
	request := func(body io.Reader) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "http://shop.test/api/storefront/v1/reviews/upload", body)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://shop.test")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	done := make(chan int, 1)
	go func() { done <- request(strings.NewReader(uploadBody)).Code }()
	<-entered
	var read atomic.Bool
	if w := request(watchedBody{strings.NewReader(uploadBody), &read}); w.Code != http.StatusTooManyRequests || read.Load() {
		t.Fatalf("second upload: %d, body read %v", w.Code, read.Load())
	}
	close(release)
	if code := <-done; code != http.StatusNotFound {
		t.Fatalf("first upload: %d", code)
	}
	go func() { <-entered }()
	if w := request(strings.NewReader(uploadBody)); w.Code != http.StatusNotFound {
		t.Fatalf("slot not returned: %d", w.Code)
	}
}

func TestUploadOperationAllowsSlowBodies(t *testing.T) {
	svc := reviews.New(reviews.Deps{Host: func(context.Context, string) (uuid.UUID, error) { return uuid.Nil, sites.ErrUnknownHost }})
	r := chi.NewRouter()
	Register(r, svc, slog.New(slog.NewTextHandler(io.Discard, nil)), false)
	srv := httptest.NewUnstartedServer(r)
	// The process-wide read timeout (platformhttp.NewServer) and Huma's 5 s
	// body deadline are shorter than a mobile upload; the upload operation
	// sets its own deadline.
	srv.Config.ReadTimeout = 200 * time.Millisecond
	srv.Start()
	defer srv.Close()
	pr, pw := io.Pipe()
	go func() {
		for _, part := range []string{uploadBody[:20], uploadBody[20:60], uploadBody[60:]} {
			time.Sleep(1900 * time.Millisecond)
			pw.Write([]byte(part))
		}
		pw.Close()
	}()
	req, _ := http.NewRequest("POST", srv.URL+"/api/storefront/v1/reviews/upload", pr)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", srv.URL)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	// 404: the body arrived and the service ran (the store is unknown).
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("slow upload: %d", resp.StatusCode)
	}
}
