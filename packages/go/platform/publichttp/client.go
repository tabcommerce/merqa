// Package publichttp provides bounded HTTPS probes of untrusted public origins.
// DNS answers are checked and pinned at dial time; environment proxies are ignored.
package publichttp

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

var ErrUnsafe = errors.New("public HTTPS endpoint required")

// ValidateURL checks URL syntax. Network classification happens again at dial.
func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return ErrUnsafe
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && !publicIP(ip) {
		return ErrUnsafe
	}
	return nil
}

var (
	globalIPv6 = netip.MustParsePrefix("2000::/3")
	reserved   = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
		// Azure's platform address (wire server, instance metadata relay): public by range, answered only inside the host's own network.
		netip.MustParsePrefix("168.63.129.16/32"),
		netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
	}
)

func publicIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	// Only allocated global IPv6 space; excludes NAT64 and other translation ranges.
	if a.Is6() && !globalIPv6.Contains(a) {
		return false
	}
	for _, p := range reserved {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

type transport struct {
	base   *http.Transport
	lookup func(context.Context, string) ([]net.IPAddr, error)
	dial   func(context.Context, string, string) (net.Conn, error)
}

// DialContext validates all DNS answers and pins a public TCP destination.
// SMTP uses the same outbound network boundary as HTTPS integrations.
func DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, ErrUnsafe
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, ErrUnsafe
	}
	for _, ip := range ips {
		if !publicIP(ip.IP) {
			return nil, ErrUnsafe
		}
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		err = dialErr
	}
	return nil, err
}

func (t *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := ValidateURL(r.URL.String()); err != nil {
		return nil, err
	}
	tr := t.base.Clone()
	tr.Proxy = nil
	tr.DisableKeepAlives = true
	// Keep ALPN and protocol handling aligned when DNS pinning sets DialContext.
	tr.ForceAttemptHTTP2 = true
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, ErrUnsafe
		}
		ips, err := t.lookup(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, ErrUnsafe
		}
		for _, ip := range ips {
			if !publicIP(ip.IP) {
				return nil, ErrUnsafe
			}
		}
		for _, ip := range ips {
			var c net.Conn
			c, err = t.dial(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return c, nil
			}
		}
		return nil, err
	}
	return tr.RoundTrip(r)
}
func client(t *transport, redirects bool) *http.Client {
	return &http.Client{Transport: t, Timeout: 10 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if !redirects {
			return http.ErrUseLastResponse
		}
		if len(via) > 3 {
			return errors.New("too many redirects")
		}
		return ValidateURL(r.URL.String())
	}}
}

// New returns a probe client. Signed requests must use followRedirects=false.
func New(followRedirects bool) *http.Client {
	return client(&transport{base: &http.Transport{TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 5 * time.Second, MaxResponseHeaderBytes: 32 << 10}, lookup: net.DefaultResolver.LookupIPAddr, dial: (&net.Dialer{Timeout: 5 * time.Second}).DialContext}, followRedirects)
}

// MerchantTransport enforces public HTTPS URLs and dial-time DNS pinning while
// keeping connection pooling enabled for high-throughput merchant Bridge traffic.
type MerchantTransport struct {
	base *http.Transport
}

// BaseTransport exposes the underlying pooled *http.Transport for wrappers that
// clone transport defaults (such as domain/origin).
func (t *MerchantTransport) BaseTransport() *http.Transport { return t.base }

func (t *MerchantTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := ValidateURL(r.URL.String()); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(r)
}

// ErrHostBusy: the merchant host already has the maximum requests in flight
// from this process. Callers answer it like an unavailable origin.
var ErrHostBusy = errors.New("merchant host busy")

// MerchantOptions configures NewMerchantClientWith.
type MerchantOptions struct {
	Timeout      time.Duration
	AllowPrivate bool
	// PerHost bounds requests in flight to one merchant host; one more is
	// refused at once with ErrHostBusy, so a slow or hostile site cannot hold
	// every shared connection and goroutine (SF2-12, API1-07). Zero: no bound.
	PerHost int
	// Shared bounds multiple clients reaching the same merchant together.
	Shared *HostBudget
}

// NewMerchantClient builds a pooled HTTP client for calling merchant WordPress/Bridge
// origins. Redirects are always refused so signed requests and headers never cross
// origins. When allowPrivate is false (non-development), every request is restricted
// to public HTTPS endpoints with dial-time DNS pinning and no environment proxy.
func NewMerchantClient(timeout time.Duration, allowPrivate bool) *http.Client {
	return NewMerchantClientWith(MerchantOptions{Timeout: timeout, AllowPrivate: allowPrivate})
}

// NewMerchantClientWith is NewMerchantClient with a per-host bulkhead.
func NewMerchantClientWith(opts MerchantOptions) *http.Client {
	base := &http.Transport{
		MaxIdleConns:          128,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	var rt http.RoundTripper = base
	if !opts.AllowPrivate {
		base.Proxy = nil
		base.DialContext = DialContext
		rt = &MerchantTransport{base: base}
	}
	budget := opts.Shared
	if budget == nil && opts.PerHost > 0 {
		budget = NewHostBudget(opts.PerHost, 0, 0)
	}
	if budget != nil {
		rt = &hostLimit{next: rt, budget: budget}
	}
	return &http.Client{
		Transport: rt,
		Timeout:   opts.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type hostLimit struct {
	next   http.RoundTripper
	budget *HostBudget
}

// HostBudget counts live responses across transports; ordinary work leaves reserved slots free.
type HostBudget struct {
	mu                               sync.Mutex
	max, cartReserve, paymentReserve int
	active                           map[string]hostUsage
}
type hostUsage struct{ total, ordinary, nonPayment int }
type capacityKey struct{}
type capacity uint8

const (
	pageCapacity capacity = iota
	cartCapacity
	paymentCapacity
)

func NewHostBudget(max, cartReserve, paymentReserve int) *HostBudget {
	if max <= 0 || cartReserve < 0 || paymentReserve < 0 || cartReserve+paymentReserve >= max {
		panic("invalid host budget")
	}
	return &HostBudget{max: max, cartReserve: cartReserve, paymentReserve: paymentReserve, active: make(map[string]hostUsage)}
}

// WithReservedSlot lets a payment operation use reserved capacity, including its reconciliation.
func WithReservedSlot(ctx context.Context) context.Context {
	return context.WithValue(ctx, capacityKey{}, paymentCapacity)
}

// WithCartSlot reserves capacity for the steps leading to checkout.
func WithCartSlot(ctx context.Context) context.Context {
	return context.WithValue(ctx, capacityKey{}, cartCapacity)
}
func (h *hostLimit) RoundTrip(r *http.Request) (*http.Response, error) {
	return h.RoundTripVia(r, h.next)
}

// BaseTransport exposes the pooled *http.Transport under the bulkhead, like
// MerchantTransport does, for wrappers that clone transport defaults.
func (h *hostLimit) BaseTransport() *http.Transport {
	switch next := h.next.(type) {
	case *http.Transport:
		return next
	case interface{ BaseTransport() *http.Transport }:
		return next.BaseTransport()
	}
	return nil
}

// RoundTripVia admits r against the same per-host bound and sends it on via
// instead of the wrapped transport. A wrapper that reaches some hosts on a
// transport of its own (domain/origin dials an in-place origin at a pinned
// address) sends through here, so those requests are counted and refused like
// every other request to that host.
func (h *hostLimit) RoundTripVia(r *http.Request, via http.RoundTripper) (*http.Response, error) {
	host := strings.TrimSuffix(strings.ToLower(r.URL.Hostname()), ".")
	if port := r.URL.Port(); port != "" && !(r.URL.Scheme == "https" && port == "443" || r.URL.Scheme == "http" && port == "80") {
		host = net.JoinHostPort(host, port)
	}
	b := h.budget
	tier, _ := r.Context().Value(capacityKey{}).(capacity)
	b.mu.Lock()
	u := b.active[host]
	if u.total >= b.max || (tier != paymentCapacity && u.nonPayment >= b.max-b.paymentReserve) || (tier == pageCapacity && u.ordinary >= b.max-b.cartReserve-b.paymentReserve) {
		b.mu.Unlock()
		return nil, ErrHostBusy
	}
	u.total++
	if tier != paymentCapacity {
		u.nonPayment++
	}
	if tier == pageCapacity {
		u.ordinary++
	}
	b.active[host] = u
	b.mu.Unlock()
	var once sync.Once
	release := func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			current := b.active[host]
			current.total--
			if tier != paymentCapacity {
				current.nonPayment--
			}
			if tier == pageCapacity {
				current.ordinary--
			}
			if current.total == 0 {
				delete(b.active, host)
			} else {
				b.active[host] = current
			}
		})
	}
	resp, err := (MerchantReadTransport{Next: via}).RoundTrip(r)
	if err != nil || resp.Body == nil {
		release()
		return resp, err
	}
	// The slot is held until the answer has been read or closed.
	resp.Body = &releasingBody{ReadCloser: resp.Body, release: release}
	return resp, nil
}

type releasingBody struct {
	io.ReadCloser
	release func()
}

func (b *releasingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.release()
	}
	return n, err
}

func (b *releasingBody) Close() error {
	defer b.release()
	return b.ReadCloser.Close()
}
