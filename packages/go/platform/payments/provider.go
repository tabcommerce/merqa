// Package payments translates server-owned ledger commands into fixed provider operations.
package payments

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalid      = errors.New("invalid payment command or connection binding")
	ErrUnknown      = errors.New("provider outcome unknown: reconcile original command")
	ErrMismatch     = errors.New("provider facts disagree with original attempt")
	ErrUnauthorized = errors.New("original provider credential rejected")
	// ErrRefused is the provider's own decoded refusal of a write: the request
	// was answered and nothing was created. It is never an unknown outcome.
	ErrRefused = errors.New("provider refused the command: nothing was created")
	token      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)
	currency   = regexp.MustCompile(`^[A-Z]{3}$`)
)

// Merchant identifies the immutable grant used by this attempt, not the current store settings.
type Merchant struct {
	Store, Source, Provider, Mode, Account string
	Generation                             int64
}
type Money struct {
	Minor    int64
	Currency string
}
type Attempt struct {
	Merchant
	Checkout         string
	Revision, Number int64
	Amount           Money
}

func (m Merchant) valid() bool {
	return token.MatchString(m.Store) && token.MatchString(m.Source) && token.MatchString(m.Account) && m.Generation > 0 && (m.Mode == "test" || m.Mode == "live")
}
func (a Attempt) bound(m Merchant) bool {
	return m.valid() && a.Merchant == m && token.MatchString(a.Checkout) && a.Revision > 0 && a.Number > 0 && a.Amount.Minor > 0 && currency.MatchString(a.Amount.Currency)
}
func digest(v any) string {
	data, _ := json.Marshal(v)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
func (a Attempt) binding() string               { return digest(a) }
func (a Attempt) key(op, command string) string { return digest([3]string{a.binding(), op, command}) }

type State string

const (
	WalletApproved       State = "wallet_approved"
	AwaitingMethod       State = "awaiting_method"
	AwaitingConfirmation State = "awaiting_confirmation"
	RequiresAction       State = "requires_action"
	Processing           State = "processing"
	Captured             State = "captured"
	Canceled             State = "canceled"
	Failed               State = "failed"
)

// Observation is returned by an authenticated read, never from a write receipt or callback.
type Observation struct {
	Reference string
	State     State
	Amount    Money
}

// errExpiredCredential is the provider's 401: the request was not processed and
// a renewable credential may be exchanged. It is still ErrUnauthorized to callers.
var errExpiredCredential = fmt.Errorf("%w", ErrUnauthorized)

// send performs one bounded HTTP request. Its caller owns the fixed endpoint,
// headers and encoded fields, and must not put the returned body into an error.
func send(ctx context.Context, transport http.RoundTripper, method, endpoint string, headers http.Header, body io.Reader) (int, []byte, error) {
	status, _, data, err := sendForReply(ctx, transport, method, endpoint, headers, body)
	return status, data, err
}

func sendForReply(ctx context.Context, transport http.RoundTripper, method, endpoint string, headers http.Header, body io.Reader) (int, http.Header, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return 0, nil, nil, ErrInvalid
	}
	req.Header = headers
	// Disable replay of a POST with an Idempotency-Key by net/http's transport.
	req.GetBody = nil
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, ErrUnknown
	}
	defer resp.Body.Close()
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return resp.StatusCode, resp.Header, nil, ErrUnknown
	}
	return resp.StatusCode, resp.Header, data, nil
}

// Deferred is the provider's own decoded answer that it did not process a write
// because of a rate limit or a busy object. Nothing was created; the same
// request, under the same idempotency key, may be sent again no sooner than
// After (zero when the provider named no wait). A caller that does not handle
// it sees an unknown outcome.
type Deferred struct{ After time.Duration }

func (Deferred) Error() string { return "provider deferred the command: send it again later" }
func (Deferred) Unwrap() error { return ErrUnknown }

// retryAfter reads Retry-After as seconds or an HTTP date. An absent or
// unreadable header is zero. A day is the most one answer can ask for.
func retryAfter(h http.Header) time.Duration {
	value := h.Get("Retry-After")
	wait := time.Duration(0)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		wait = time.Duration(min(max(seconds, 0), 86400)) * time.Second
	} else if at, err := http.ParseTime(value); err == nil {
		wait = time.Until(at)
	}
	return min(max(wait, 0), 24*time.Hour)
}

// rejection is implemented by the target of a write whose provider answers a
// request it did not carry out with a recognisable error document. It returns
// ErrRefused, a Deferred, or nil when the answer proves nothing.
type rejection interface {
	rejected(status int, h http.Header, body []byte) error
}

// exchange sends one request and decodes a successful JSON answer. No raw
// provider payload or secret reaches errors.
func exchange(ctx context.Context, transport http.RoundTripper, method, endpoint string, headers http.Header, body io.Reader, out any) error {
	status, reply, data, err := sendForReply(ctx, transport, method, endpoint, headers, body)
	switch {
	case status == 401:
		return errExpiredCredential
	case status == 403:
		return ErrUnauthorized
	case err != nil:
		return err
	case status < 200 || status >= 300:
		if r, ok := out.(rejection); ok {
			if err := r.rejected(status, reply, data); err != nil {
				return err
			}
		}
		return ErrUnknown
	case json.Unmarshal(data, out) != nil:
		return ErrUnknown
	}
	return nil
}

func reference(s, prefix string) bool {
	return strings.HasPrefix(s, prefix) && len(s) > len(prefix) && token.MatchString(s)
}
