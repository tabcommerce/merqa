// Package unsubscribe records RFC 8058 one-click unsubscribes from review emails (notifications.md "One-click
// unsubscribe"). Only URLs the platform issued are recorded: a review unsubscribe-only token sealed with the store's
// review key. The request is recorded in PostgreSQL before the answer, with the Bridge's credential sealed for Jobs,
// which makes the existing Bridge call; the opt-out itself stays in Woo.
package unsubscribe

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/reviewtoken"
	"tabcommerce.io/platform/sealedbox"
)

// ErrUnknownHost: no store with a verified Woo connection answers on the host (or, from ReviewKey, the store has
// no review key): no URL can have been issued for it.
var ErrUnknownHost = errors.New("no store answers on this host")

// ErrUnavailable: the request cannot be recorded here now (no database, Jobs' keys not published); the caller
// answers 503 so the mailbox provider retries.
var ErrUnavailable = errors.New("one-click unsubscribe cannot be recorded here")

// ErrFull: the store already holds Cap requests waiting for its Bridge; the caller answers 503.
var ErrFull = errors.New("too many one-click unsubscribes are waiting for this store")

// Cap bounds a store's requests that still hold a credential (pending or failed). Jobs drains 30 a minute per
// store, so 20,000 is eleven hours of a store's WordPress answering at that rate, or an outage during which far
// more recipients unsubscribed than any store's campaign produces (a 2% unsubscribe rate on a million emails);
// past it the provider is told 503 and retries, never 200.
const Cap = 20000

// Outcome of a one-click POST.
type Outcome int

const (
	// Recorded: the request is in the database (now or already); the caller answers 200.
	Recorded Outcome = iota
	// NotIssued: the URL is not one the platform issued for this host's store; nothing is recorded and the caller
	// answers 404.
	NotIssued
)

// Directory is what Jobs publishes: its sealing public keys, current first.
type Directory struct {
	Jobs []sealedbox.PublicKey
}

// Recording is the database's answer to a record attempt.
type Recording struct {
	Present  bool // the token's row already exists (whatever its state; it is unique until pruned)
	Pending  int  // the store's requests still holding a credential
	Inserted bool
}

type Deps struct {
	// Store resolves the request host to its store on any of the store's domains with a verified connection,
	// whatever the store's pause state. ErrUnknownHost when none.
	Store func(context.Context, string) (uuid.UUID, error)
	// ReviewKey is the store's review token key; ErrUnknownHost when the store has none.
	ReviewKey func(context.Context, uuid.UUID) ([]byte, error)
	// Directory reads Jobs' published keys; ErrUnavailable when Jobs has published none.
	Directory func(context.Context) (Directory, error)
	// Record inserts the request (or reports why it did not) and returns after the commit.
	Record func(ctx context.Context, store uuid.UUID, tokenHash, sealed []byte, cap int) (Recording, error)
	Now    func() time.Time
}

type Service struct {
	deps Deps

	mu      sync.Mutex
	seal    *sealedbox.PublicKey // Jobs' current key, from the last good read
	readAt  time.Time
	readErr error
}

// directoryFresh and directoryRetry: a good read is used for a minute; a read that gave nothing usable is tried
// again after a few seconds.
const (
	directoryFresh = time.Minute
	directoryRetry = 5 * time.Second
)

func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{deps: d}
}

// Request is what Jobs opens: the Bridge call's credential.
type Request = notifications.UnsubscribeRequest

// Accept records a one-click POST whose URL the platform issued. NotIssued means nothing was recorded and nothing
// ever will be for that URL; an error means nothing was recorded now (503).
func (s *Service) Accept(ctx context.Context, host, kind, token string) (Outcome, error) {
	if kind != notifications.UnsubscribeReviews || !notifications.ValidReviewToken(token) {
		return NotIssued, nil
	}
	store, err := s.deps.Store(ctx, normalHost(host))
	if errors.Is(err, ErrUnknownHost) {
		return NotIssued, nil
	}
	if err != nil {
		return 0, err
	}
	key, err := s.deps.ReviewKey(ctx, store)
	if errors.Is(err, ErrUnknownHost) {
		return NotIssued, nil
	}
	if err != nil {
		return 0, err
	}
	// Only the unsubscribe-only token: the purchase token never travels in a URL path.
	claim, err := reviewtoken.OpenUnsubscribe(key, token, store.String())
	if err != nil {
		return NotIssued, nil
	}
	jobs, err := s.jobsKey(ctx)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(Request{Order: claim.Order, Binding: claim.Binding})
	if err != nil {
		return 0, err
	}
	sealed, err := jobs.Seal(raw)
	if err != nil {
		return 0, err
	}
	if s.deps.Record == nil {
		return 0, ErrUnavailable
	}
	recording, err := s.deps.Record(ctx, store, TokenHash(token), sealed, Cap)
	switch {
	case err != nil:
		return 0, err
	case recording.Inserted || recording.Present:
		return Recorded, nil
	case recording.Pending >= Cap:
		return 0, ErrFull
	}
	// Record never answers nothing inserted, nothing present and room left: an insert that conflicts found the
	// token's row, which is unique whatever its state (TestConcurrentClicksAreOneRow). Should a Record ever do so,
	// the answer is 503, never Recorded without a row.
	return 0, fmt.Errorf("%w: the request could not be inserted", ErrUnavailable)
}

// Check reports whether one-click requests can be recorded: Jobs has published its keys. The Storefront waits for
// it at start (Await) and answers it on /healthz/oneclick.
func (s *Service) Check(ctx context.Context) error {
	_, err := s.jobsKey(ctx)
	return err
}

// KeyWait is how long a starting Storefront waits for Jobs' keys before it reports that one-click requests
// cannot be recorded. Jobs publishes them on its first sweep, which in one process starts after the Storefront
// (and on a fresh database there is nothing to read until then), so a first start waits a few seconds.
const KeyWait = time.Minute

// Await checks at start, every few seconds, that one-click requests can be recorded. While Jobs has not published
// its keys yet the wait is logged at Info; past wait a failed check is an error (Jobs is not running or cannot
// write). Requests meanwhile answer 503, and read the directory again on their own (jobsKey), so none needs Await.
func (s *Service) Await(ctx context.Context, logger *slog.Logger, every, wait time.Duration) {
	start, waiting := s.deps.Now(), false
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		err := s.Check(ctx)
		switch {
		case err == nil:
			if waiting {
				logger.InfoContext(ctx, "one-click unsubscribes can be recorded: Jobs published its sealing keys")
			}
			return
		case ctx.Err() != nil:
			return
		case s.deps.Now().Sub(start) >= wait:
			logger.ErrorContext(ctx, "one-click unsubscribes cannot be recorded", "error", err, "waited", wait.String())
			return
		case !waiting:
			logger.InfoContext(ctx, "one-click unsubscribes wait for Jobs to publish its sealing keys", "reason", err)
			waiting = true
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// jobsKey is Jobs' current sealing key: a good read is used for a minute; after a read that gave nothing usable
// (no row, no key, a database error) the directory is read again once the last read is a few seconds old.
func (s *Service) jobsKey(ctx context.Context) (sealedbox.PublicKey, error) {
	s.mu.Lock()
	now := s.deps.Now()
	if s.seal != nil && now.Sub(s.readAt) < directoryFresh {
		key := *s.seal
		s.mu.Unlock()
		return key, nil
	}
	if s.readErr != nil && now.Sub(s.readAt) < directoryRetry {
		err := s.readErr
		s.mu.Unlock()
		return sealedbox.PublicKey{}, err
	}
	s.mu.Unlock()
	key, err := s.read(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readAt = now
	if err != nil {
		s.seal, s.readErr = nil, err
		return sealedbox.PublicKey{}, err
	}
	s.seal, s.readErr = &key, nil
	return key, nil
}

func (s *Service) read(ctx context.Context) (sealedbox.PublicKey, error) {
	if s.deps.Directory == nil {
		return sealedbox.PublicKey{}, ErrUnavailable
	}
	dir, err := s.deps.Directory(ctx)
	if err != nil {
		return sealedbox.PublicKey{}, err
	}
	if len(dir.Jobs) == 0 {
		return sealedbox.PublicKey{}, fmt.Errorf("%w: Jobs has published no sealing key", ErrUnavailable)
	}
	return dir.Jobs[0], nil
}

// TokenHash is the SHA-256 of the token: one row per token whatever its state, and Jobs matches queued review mail
// against it.
func TokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// Store is the store a one-click request on host is for, on any of its domains and whatever its pause state; the
// central edge guard resolves the path with it.
func (s *Service) Store(ctx context.Context, host string) (uuid.UUID, error) {
	return s.deps.Store(ctx, normalHost(host))
}

func normalHost(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(host)
}
