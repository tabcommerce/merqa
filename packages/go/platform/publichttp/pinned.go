package publichttp

import (
	"container/list"
	"context"
	"net"
	"net/http"
	"sync"
	"time"
)

const maxPinnedTransports = 128

// PublicAddress accepts only globally routable literal addresses. Hostnames are
// deliberately excluded: resolving the storefront after cutover would loop.
func PublicAddress(value string) bool { return publicIP(net.ParseIP(value)) }

type pinnedKey struct {
	host string
	ip   string
}

type pinnedEntry struct {
	key pinnedKey
	tr  *http.Transport
}

// PinnedTransport changes only the TCP destination. URL, Host, TLS SNI and
// certificate identity remain the original HTTPS hostname. Lookup errors fail
// closed; an empty pin preserves the caller's existing transport behavior.
// Per-(host, ip) transports are cached in a bounded LRU so keep-alive and HTTP/2
// pools are reused without leaking idle connections or goroutines.
type PinnedTransport struct {
	base   *http.Transport
	lookup func(context.Context, string) (string, error)
	dial   func(context.Context, string, string) (net.Conn, error)

	mu    sync.Mutex
	order *list.List
	cache map[pinnedKey]*list.Element
	limit int
}

func NewPinnedTransport(base *http.Transport, lookup func(context.Context, string) (string, error)) *PinnedTransport {
	if base == nil {
		base = http.DefaultTransport.(*http.Transport)
	}
	return &PinnedTransport{
		base:   base.Clone(),
		lookup: lookup,
		dial:   (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		order:  list.New(),
		cache:  make(map[pinnedKey]*list.Element),
		limit:  maxPinnedTransports,
	}
}

func (t *PinnedTransport) transportFor(host, ip string) *http.Transport {
	key := pinnedKey{host: host, ip: ip}
	t.mu.Lock()
	if t.order == nil {
		t.order = list.New()
		t.cache = make(map[pinnedKey]*list.Element)
		if t.limit <= 0 {
			t.limit = maxPinnedTransports
		}
	}
	if el, ok := t.cache[key]; ok {
		t.order.MoveToFront(el)
		tr := el.Value.(*pinnedEntry).tr
		t.mu.Unlock()
		return tr
	}
	tr := t.base.Clone()
	tr.Proxy = nil
	tr.DisableKeepAlives = false
	tr.ForceAttemptHTTP2 = true
	tr.DialTLSContext = nil
	tr.DialTLS = nil
	tr.TLSHandshakeTimeout = 5 * time.Second
	if tr.MaxIdleConnsPerHost < 16 {
		tr.MaxIdleConnsPerHost = 16
	}
	if tr.IdleConnTimeout == 0 {
		tr.IdleConnTimeout = 90 * time.Second
	}
	if tr.TLSClientConfig != nil {
		tr.TLSClientConfig = tr.TLSClientConfig.Clone()
		tr.TLSClientConfig.InsecureSkipVerify = false
		tr.TLSClientConfig.ServerName = host
	}
	dial := t.dial
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dial(ctx, network, net.JoinHostPort(ip, "443"))
	}
	el := t.order.PushFront(&pinnedEntry{key: key, tr: tr})
	t.cache[key] = el
	var evicted *http.Transport
	if t.order.Len() > t.limit {
		back := t.order.Back()
		if back != nil {
			t.order.Remove(back)
			entry := back.Value.(*pinnedEntry)
			delete(t.cache, entry.key)
			evicted = entry.tr
		}
	}
	t.mu.Unlock()
	if evicted != nil {
		evicted.CloseIdleConnections()
	}
	return tr
}

// CloseIdleConnections closes idle connections on the base and all cached pinned transports.
func (t *PinnedTransport) CloseIdleConnections() {
	t.base.CloseIdleConnections()
	t.mu.Lock()
	transports := make([]*http.Transport, 0, len(t.cache))
	for _, el := range t.cache {
		transports = append(transports, el.Value.(*pinnedEntry).tr)
	}
	t.mu.Unlock()
	for _, tr := range transports {
		tr.CloseIdleConnections()
	}
}

func (t *PinnedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	ip, err := t.lookup(r.Context(), r.URL.Hostname())
	if err != nil {
		return nil, err
	}
	if ip == "" {
		return t.base.RoundTrip(r)
	}
	if ValidateURL(r.URL.String()) != nil || !PublicAddress(ip) || (r.Host != "" && r.Host != r.URL.Host) {
		return nil, ErrUnsafe
	}
	return t.transportFor(r.URL.Hostname(), ip).RoundTrip(r)
}
