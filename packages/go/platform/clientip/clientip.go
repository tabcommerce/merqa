// Package clientip resolves the client address behind trusted reverse proxies
// and turns it into a rate-limit key. It uses only the standard library, so the
// separately deployed apps can share it with the API.
package clientip

import (
	"fmt"
	"net/http"
	"net/netip"
	"net/textproto"
	"os"
	"strings"
)

// DefaultHeader is the forwarded header read when CLIENT_IP_HEADER is unset.
const DefaultHeader = "X-Forwarded-For"

var defaultTrusted = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}

// Resolver honours a forwarded header only when the TCP peer is a trusted proxy.
// The zero value trusts loopback and reads X-Forwarded-For.
type Resolver struct {
	trusted []netip.Prefix
	header  string
}

// FromEnv reads TRUSTED_PROXIES (comma-separated CIDRs or addresses; replaces
// the loopback default) and CLIENT_IP_HEADER (default X-Forwarded-For).
func FromEnv() (Resolver, error) {
	return Parse(os.Getenv("TRUSTED_PROXIES"), os.Getenv("CLIENT_IP_HEADER"))
}

// Parse builds a resolver; blank values keep the defaults.
func Parse(trustedProxies, header string) (Resolver, error) {
	var r Resolver
	for _, raw := range strings.Split(trustedProxies, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			addr, addrErr := netip.ParseAddr(raw)
			if addrErr != nil {
				return Resolver{}, fmt.Errorf("TRUSTED_PROXIES: %q is not a CIDR or an IP address", raw)
			}
			prefix = netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen())
		}
		if prefix.Addr().Is4In6() {
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), max(prefix.Bits()-96, 0))
		}
		r.trusted = append(r.trusted, prefix.Masked())
	}
	if header = strings.TrimSpace(header); header != "" {
		if strings.ContainsFunc(header, func(c rune) bool { return c <= ' ' || c >= 0x7f || strings.ContainsRune(`"(),/:;<=>?@[\]{}`, c) }) {
			return Resolver{}, fmt.Errorf("CLIENT_IP_HEADER: %q is not a header name", header)
		}
		r.header = textproto.CanonicalMIMEHeaderKey(header)
	}
	return r, nil
}

// Header is the forwarded header the resolver reads.
func (r Resolver) Header() string {
	if r.header == "" {
		return DefaultHeader
	}
	return r.header
}

func (r Resolver) trusts(addr netip.Addr) bool {
	trusted := r.trusted
	if trusted == nil {
		trusted = defaultTrusted
	}
	for _, prefix := range trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// Address is the client address: the peer itself, or, when the peer is a
// trusted proxy, the rightmost untrusted address of the forwarded header values
// (in the order received). It is false when the peer is not an IP address.
func (r Resolver) Address(peer string, forwarded []string) (netip.Addr, bool) {
	addr, ok := parse(peer)
	if !ok || !r.trusts(addr) {
		return addr, ok
	}
	var hops []string
	for _, value := range forwarded {
		hops = append(hops, strings.Split(value, ",")...)
	}
	var client netip.Addr
	for i := len(hops) - 1; i >= 0; i-- {
		hop, ok := parse(strings.TrimSpace(hops[i]))
		if !ok {
			// Everything left of a hop no trusted proxy wrote is the client's own text.
			return addr, true
		}
		client = hop
		if !r.trusts(hop) {
			break
		}
	}
	if client.IsValid() {
		return client, true
	}
	return addr, true
}

// Key is the rate-limit key of the client: the IPv4 address, or the IPv6 /64.
// A peer that is not an IP address is its own key.
func (r Resolver) Key(peer string, forwarded []string) string {
	addr, ok := r.Address(peer, forwarded)
	if !ok {
		return peer
	}
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

// RequestKey is Key for a net/http request.
func (r Resolver) RequestKey(req *http.Request) string {
	return r.Key(req.RemoteAddr, req.Header.Values(r.Header()))
}

// parse reads "ip", "ip:port" or "[ip]:port" and unmaps IPv4-mapped IPv6.
func parse(raw string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		addrPort, portErr := netip.ParseAddrPort(raw)
		if portErr != nil {
			return netip.Addr{}, false
		}
		addr = addrPort.Addr()
	}
	return addr.WithZone("").Unmap(), true
}
