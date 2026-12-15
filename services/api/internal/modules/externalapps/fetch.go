// Package externalapps implements the store side of external app authorization.
package externalapps

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/publichttp"
)

var (
	ErrRateLimited = errors.New("external app metadata fetch limit reached")
	ErrFetch       = errors.New("external app metadata unavailable")
	ErrContentType = errors.New("expected application/json metadata")
	ErrSize        = errors.New("external app metadata exceeds 32 KiB")
)

type result struct {
	done    chan struct{}
	doc     externalapp.Document
	err     error
	expires time.Time
}

// Return an independent snapshot even to concurrent waiters.
func (r *result) copy() (externalapp.Document, error) {
	d := r.doc
	d.Snapshot = slices.Clone(d.Snapshot)
	d.RedirectURIs = slices.Clone(d.RedirectURIs)
	d.ResponseTypes = slices.Clone(d.ResponseTypes)
	d.GrantTypes = slices.Clone(d.GrantTypes)
	d.Merqa.WebhookHosts = slices.Clone(d.Merqa.WebhookHosts)
	return d, r.err
}

// Fetcher is shared by all owner sessions in one store process.
type Fetcher struct {
	client      *http.Client
	development bool
	now         func() time.Time

	mu      sync.Mutex
	starts  []time.Time
	cache   map[string]*result
	pending map[string]*result
}

func NewFetcher() *Fetcher {
	return &Fetcher{
		client:      publichttp.NewProbe(publichttp.ProbeOptions{}),
		development: os.Getenv("APP_ENV") == "development",
		now:         time.Now,
		cache:       make(map[string]*result),
		pending:     make(map[string]*result),
	}
}

// Fetch must be called after owner authentication and before opening a transaction.
func (f *Fetcher) Fetch(ctx context.Context, id string) (externalapp.Document, error) {
	u, err := externalapp.ParseClientID(id, f.development)
	if err != nil {
		return externalapp.Document{}, err
	}
	if err = ctx.Err(); err != nil {
		return externalapp.Document{}, err
	}

	f.mu.Lock()
	now := f.now()
	if hit := f.cache[id]; hit != nil && now.Before(hit.expires) {
		f.mu.Unlock()
		return hit.copy()
	}
	if running := f.pending[id]; running != nil {
		f.mu.Unlock()
		return running.wait(ctx)
	}
	for len(f.starts) > 0 && !now.Before(f.starts[0].Add(time.Minute)) {
		f.starts = f.starts[1:]
	}
	if len(f.starts) >= 10 {
		f.mu.Unlock()
		return externalapp.Document{}, ErrRateLimited
	}
	f.starts = append(f.starts, now)
	r := &result{done: make(chan struct{})}
	f.pending[id] = r
	f.mu.Unlock()

	// Shared work owns its five-second deadline. A closing tab only stops
	// that caller's wait and cannot cancel other owners' requests.
	go f.complete(context.WithoutCancel(ctx), id, u.Scheme == "http", r)
	return r.wait(ctx)
}

func (r *result) wait(ctx context.Context) (externalapp.Document, error) {
	select {
	case <-r.done:
		return r.copy()
	case <-ctx.Done():
		return externalapp.Document{}, ctx.Err()
	}
}

func (f *Fetcher) complete(ctx context.Context, id string, loopback bool, r *result) {
	r.doc, r.err = f.request(ctx, id, loopback)
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.pending, id)
	if r.err == nil {
		delete(f.cache, id)
		if len(f.cache) >= 32 {
			var oldest string
			for k, v := range f.cache {
				if oldest == "" || v.expires.Before(f.cache[oldest].expires) {
					oldest = k
				}
			}
			delete(f.cache, oldest)
		}
		r.expires = f.now().Add(5 * time.Minute)
		f.cache[id] = r
	}
	close(r.done)
}

// Only ParseClientID can select this path. Pin localhost to loopback without DNS.
func developmentClient() *http.Client {
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 32 << 10}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, publichttp.ErrUnsafe
		}
		if host == "localhost" {
			host = "127.0.0.1"
		}
		if !net.ParseIP(host).IsLoopback() {
			return nil, publichttp.ErrUnsafe
		}
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(host, port))
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (f *Fetcher) request(ctx context.Context, id string, loopback bool) (externalapp.Document, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var empty externalapp.Document
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, id, nil)
	if err != nil {
		return empty, externalapp.ErrClientID
	}
	req.Header.Set("Accept", "application/json")
	client := f.client
	if loopback {
		client = developmentClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, publichttp.ErrUnsafe) {
			return empty, publichttp.ErrUnsafe
		}
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		return empty, ErrFetch
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return empty, ErrFetch
	}
	typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || typ != "application/json" || len(resp.Header.Values("Content-Type")) != 1 {
		return empty, ErrContentType
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, externalapp.MaxMetadataBytes+1))
	// A transport can finish with EOF as the deadline fires. Check even
	// on a clean read so a timeout cannot become a manifest error.
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if err != nil {
		return empty, ErrFetch
	}
	if len(raw) > externalapp.MaxMetadataBytes {
		return empty, ErrSize
	}
	return externalapp.ParseManifest(id, raw, integrations.OwnerScopes, f.development)
}
