// Package cdnpurge delivers committed shop invalidations outside database transactions.
package cdnpurge

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/hostsignal"
)

type Service struct {
	Queries *sqlc.Queries
	Host    *hostsignal.Client
	// Open checks the restore quarantine before a lease is acquired.
	Open func(context.Context) (bool, error)
}

// Deliver consumes one due event. A crashed worker's lease expires after one
// minute. The attempt number fences a late completion from a previous lease.
func (s *Service) Deliver(ctx context.Context) (bool, error) {
	if s.Host == nil {
		return false, nil
	}
	if s.Open == nil {
		return false, errors.New("missing store-open check for CDN purge delivery")
	}
	open, err := s.Open(ctx)
	if !open || err != nil {
		return false, err
	}
	claim, err := s.Queries.ClaimCDNPurge(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	out := sqlc.FinishCDNPurgeParams{EventID: claim.EventID, Attempts: claim.Attempts, Outcome: "dead", Reason: "attempts_exhausted"}
	if claim.Attempts <= 8 {
		code, err := s.Host.Purge(ctx, claim.EventID, claim.Revision)
		switch {
		case err == nil && code >= 200 && code < 300:
			out.Outcome = "delivered"
			out.Reason = ""
		case code == http.StatusConflict:
			out.Reason = "revision_conflict"
		default:
			out.Reason = "network_error"
			if code != 0 {
				out.Reason = "http_" + strconv.Itoa(code)
			}
			if claim.Attempts < 8 && (err != nil || code >= 500 || code == 429 || code == 408) {
				out.Outcome = "pending"
				out.DelaySeconds = 1 << (claim.Attempts - 1)
			}
		}
	}
	_, err = s.Queries.FinishCDNPurge(ctx, out)
	return true, err
}
