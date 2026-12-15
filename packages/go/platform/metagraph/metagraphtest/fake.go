// Package metagraphtest is an in-memory Graph API for tests of Meta Conversions API. It enforces the
// same request rules as the real API where this repository depends on them: a merchant's dataset
// token as a bearer header only (never in the URL, no appsecret_proof) and the events payload shape.
package metagraphtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
)

// Fake serves Graph requests. Zero values are ready after New.
type Fake struct {
	mu        sync.Mutex
	Datasets  map[string]string // pixel ID -> merchant token
	Purchases []map[string]any  // accepted events bodies
	// Fail answers the next N requests whose "METHOD path" has this prefix with the given error.
	Fail   map[string]Failure
	Calls  []string
	Leaks  []string // requests that carried a token in the URL
	Server *httptest.Server
}

// Failure is an injected Graph error.
type Failure struct {
	Status, Code, Times int
	Transient           bool
}

// New starts a fake.
func New() *Fake {
	f := &Fake{Datasets: map[string]string{}, Fail: map[string]Failure{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	return f
}

// Close stops the server.
func (f *Fake) Close() { f.Server.Close() }

// HTTP is a client whose requests to graph.facebook.com reach the fake.
func (f *Fake) HTTP() *http.Client {
	target, _ := url.Parse(f.Server.URL)
	return &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "graph.facebook.com" {
			return nil, fmt.Errorf("unexpected host %s", r.URL.Host)
		}
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = target.Scheme, target.Host
		return http.DefaultTransport.RoundTrip(r)
	})}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func writeError(w http.ResponseWriter, status, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"error":{"message":"fake error with secret detail","type":"OAuthException","code":%d,"fbtrace_id":"X"}}`, code)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// serve answers a dataset read (GET /{pixel}?fields=id) and an events post (POST /{pixel}/events).
func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 2 || !strings.HasPrefix(parts[0], "v") {
		writeError(w, 404, 803)
		return
	}
	path := "/" + strings.Join(parts[1:], "/")
	call := r.Method + " " + path
	f.Calls = append(f.Calls, call)
	for prefix, fail := range f.Fail {
		if strings.HasPrefix(call, prefix) && fail.Times > 0 {
			fail.Times--
			f.Fail[prefix] = fail
			if fail.Transient {
				w.WriteHeader(fail.Status)
				writeJSON(w, map[string]any{"error": map[string]any{"code": fail.Code, "is_transient": true}})
			} else {
				writeError(w, fail.Status, fail.Code)
			}
			return
		}
	}
	q := r.URL.Query()
	if q.Has("access_token") || q.Has("input_token") {
		f.Leaks = append(f.Leaks, call+" token in URL")
	}
	if !(r.Method == "GET" && q.Get("fields") == "id") && !strings.HasSuffix(path, "/events") {
		writeError(w, 404, 803)
		return
	}
	pixel := parts[1]
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if bearer == "" || f.Datasets[pixel] != bearer || q.Has("appsecret_proof") {
		writeError(w, 400, 190)
		return
	}
	if r.Method == "GET" && len(parts) == 2 {
		writeJSON(w, map[string]string{"id": pixel})
		return
	}
	var body map[string]any
	if r.Method != "POST" || len(parts) != 3 || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&body) != nil {
		writeError(w, 400, 100)
		return
	}
	events, ok := body["data"].([]any)
	if !ok || len(events) == 0 || len(events) > 1000 {
		writeError(w, 400, 100)
		return
	}
	f.Purchases = append(f.Purchases, body)
	writeJSON(w, map[string]any{"events_received": len(events), "messages": []string{}, "fbtrace_id": "X"})
}
