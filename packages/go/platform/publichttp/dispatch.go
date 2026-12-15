// Regional readers carry one dispatch record through all merchant transports.
// The absolute deadline also bounds reads which outlive their first singleflight waiter.
package publichttp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"
)

type dispatchKey struct{}
type MerchantDispatch struct {
	until         time.Time
	sent, timeout atomic.Bool
}

func TrackMerchantDispatch(ctx context.Context, until time.Time) (context.Context, *MerchantDispatch) {
	d := &MerchantDispatch{until: until}
	return context.WithValue(ctx, dispatchKey{}, d), d
}

func (d *MerchantDispatch) Sent() bool { return d != nil && d.sent.Load() }
func (d *MerchantDispatch) TimedOut() bool {
	return d.Sent() && (d.timeout.Load() || (!d.until.IsZero() && !time.Now().Before(d.until)))
}

// MerchantReadTransport tracks only actual merchant traffic. Runtime manifest fetches,
// host validation, origin lookup and refused admissions do not enter the network trace.
type MerchantReadTransport struct{ Next http.RoundTripper }

func (t MerchantReadTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	d, _ := r.Context().Value(dispatchKey{}).(*MerchantDispatch)
	if d == nil {
		return t.Next.RoundTrip(r)
	}
	ctx := r.Context()
	cancel := func() {}
	if !d.until.IsZero() {
		ctx, cancel = context.WithDeadline(ctx, d.until)
	}
	if err := ctx.Err(); err != nil {
		cancel()
		return nil, err
	}
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		ConnectStart: func(network, address string) { d.sent.Store(true) },
		GotConn:      func(httptrace.GotConnInfo) { d.sent.Store(true) },
	})
	resp, err := t.Next.RoundTrip(r.WithContext(ctx))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			d.timeout.Store(true)
		}
		cancel()
		return nil, err
	}
	if resp.StatusCode == http.StatusGatewayTimeout {
		d.timeout.Store(true)
	}
	if resp.Body == nil {
		cancel()
		return resp, nil
	}
	resp.Body = &dispatchBody{ReadCloser: resp.Body, ctx: ctx, cancel: cancel, dispatch: d}
	return resp, nil
}

type dispatchBody struct {
	io.ReadCloser
	ctx      context.Context
	cancel   context.CancelFunc
	dispatch *MerchantDispatch
}

func (b *dispatchBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(b.ctx.Err(), context.DeadlineExceeded) {
			b.dispatch.timeout.Store(true)
		}
		b.cancel()
	}
	return n, err
}
func (b *dispatchBody) Close() error { defer b.cancel(); return b.ReadCloser.Close() }

type dispatchedFailure struct {
	error
	timeout bool
}

func (e dispatchedFailure) Unwrap() error { return e.error }

// SharedMerchantFailure carries dispatch provenance with a coalesced read's error.
// Every waiter can then answer Edge consistently, including across nested page flights.
func SharedMerchantFailure(ctx context.Context, err error) error {
	d, _ := ctx.Value(dispatchKey{}).(*MerchantDispatch)
	if err == nil || !d.Sent() {
		return err
	}
	return dispatchedFailure{err, d.TimedOut()}
}
func ObserveSharedFailure(ctx context.Context, err error) error {
	d, _ := ctx.Value(dispatchKey{}).(*MerchantDispatch)
	var failure dispatchedFailure
	if d != nil && errors.As(err, &failure) {
		d.sent.Store(true)
		if failure.timeout {
			d.timeout.Store(true)
		}
	}
	return err
}
