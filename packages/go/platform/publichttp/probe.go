package publichttp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"time"
)

// ProbeOptions supplies network dependencies for single-hop metadata probes.
// Defaults use the system resolver, interfaces and trust store. Dial receives
// only numeric destinations after all answers have passed the network policy.
type ProbeOptions struct {
	Lookup     func(context.Context, string) ([]net.IPAddr, error)
	LocalAddrs func() ([]net.Addr, error)
	Dial       func(context.Context, string, string) (net.Conn, error)
	RootCAs    *x509.CertPool
}

// NewProbe adds local-interface exclusion to the standard pinned transport.
// A public IP assigned to this host is still a local destination.
func NewProbe(o ProbeOptions) *http.Client {
	if o.Lookup == nil {
		o.Lookup = net.DefaultResolver.LookupIPAddr
	}
	if o.LocalAddrs == nil {
		o.LocalAddrs = net.InterfaceAddrs
	}
	if o.Dial == nil {
		o.Dial = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
	}
	c := New(false)
	tr := c.Transport.(*transport)
	tr.base.TLSClientConfig = &tls.Config{RootCAs: o.RootCAs}
	tr.base.DisableCompression = true
	tr.dial = o.Dial
	tr.lookup = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		answers, err := o.Lookup(ctx, host)
		if err != nil {
			return nil, err
		}
		locals, err := o.LocalAddrs()
		if err != nil {
			return nil, ErrUnsafe
		}
		for _, addr := range locals {
			local, ok := addr.(*net.IPNet)
			if !ok {
				return nil, ErrUnsafe
			}
			for _, answer := range answers {
				if local.IP.Equal(answer.IP) {
					return nil, ErrUnsafe
				}
			}
		}
		return answers, nil
	}
	return c
}
