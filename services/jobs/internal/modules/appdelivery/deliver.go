package appdelivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/publichttp"
)

// The bounds of one delivery round (application-events.md "Retries"), shared by every target's delivery
// task.
const (
	MaxAttempts = 6
	// Window is a round's deadline.
	Window = 24 * time.Hour
	// Lease is how long a claimed delivery is left alone; a send takes at most SendTimeout.
	Lease       = 2 * time.Minute
	SendTimeout = 15 * time.Second
	// Retention keeps finished deliveries a month (an owner can retry a failed one for 30 days).
	Retention  = 31 * 24 * time.Hour
	pruneEvery = time.Minute
)

// RetryAfter is the wait before the attempt after the n-th failed one.
var RetryAfter = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

func stamp(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// Allowed says whether a delivery may go to the URL: public HTTPS on the default port, or loopback HTTP
// in development.
func Allowed(raw string, loopback bool) bool {
	if publichttp.ValidateURL(raw) == nil {
		return true
	}
	u, err := url.Parse(raw)
	return loopback && err == nil && u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost")
}

// Outcome is one attempt's result. Sent is false when the endpoint was never reached or did not answer:
// the outcome is unknown and the same event is sent again (the receiver deduplicates on its ID). Refused:
// the destination is not one deliveries may go to (not public HTTPS, or a name that resolves to a private
// or reserved address), or could not be read; nothing was sent and nothing will be. TimedOut: no
// answer came within the client's or the send's time limit (the host is silent, not refusing).
type Outcome struct {
	Status   int
	Sent     bool
	Refused  bool
	TimedOut bool
}

// Request is one signed delivery.
type Request struct {
	URL, Secret, Topic string
	Event, Delivery    uuid.UUID
	Body               []byte
}

// Send makes one attempt with the headers receivers verify: event, delivery, topic and the signature
// over the exact body.
func Send(ctx context.Context, client *http.Client, loopback bool, now time.Time, r Request) Outcome {
	if !Allowed(r.URL, loopback) {
		return Outcome{Refused: true}
	}
	ctx, cancel := context.WithTimeout(ctx, SendTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader(r.Body))
	if err != nil {
		return Outcome{Refused: true}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderEvent, r.Event.String())
	req.Header.Set(HeaderDelivery, r.Delivery.String())
	req.Header.Set(HeaderTopic, r.Topic)
	req.Header.Set(HeaderSignature, Signature(r.Secret, now, r.Body))
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, publichttp.ErrUnsafe) {
			// The name resolved to an address deliveries never go to: no connection was opened.
			return Outcome{Refused: true}
		}
		var timeout interface{ Timeout() bool }
		return Outcome{TimedOut: errors.As(err, &timeout) && timeout.Timeout()}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return Outcome{Status: resp.StatusCode, Sent: true}
}

// Finish is how an attempt is recorded: accepted on 2xx; again later when the outcome is uncertain (no
// answer, 408, 429, 5xx) and attempts and time remain; otherwise failed, or expired when the round's
// deadline ends a store topic (store: the row has a body; control-plane topics fail).
func Finish(id uuid.UUID, attempts, round int32, deadline, now time.Time, store bool, o Outcome) sqlc.FinishAppDeliveryParams {
	params := sqlc.FinishAppDeliveryParams{ID: id, Attempts: attempts, Round: round, NextAttemptAt: now, State: "failed", Reason: "endpoint_rejected", FinishedAt: stamp(now), Now: now}
	if o.Sent && o.Status > 0 {
		params.LastStatus = pgtype.Int4{Int32: int32(o.Status), Valid: true}
	}
	uncertain := !o.Refused && (!o.Sent || o.Status == http.StatusRequestTimeout || o.Status == http.StatusTooManyRequests || o.Status >= 500)
	switch {
	case o.Refused:
		params.Reason = "destination_refused"
	case o.Status >= 200 && o.Status < 300:
		params.State, params.Reason = "accepted", "accepted"
	case uncertain && int(attempts) >= MaxAttempts:
		params.Reason = "attempt_limit"
	case uncertain:
		next := now.Add(RetryAfter[min(int(attempts), len(RetryAfter))-1])
		if next.Before(deadline) {
			params.State, params.NextAttemptAt, params.FinishedAt = "retry", next, pgtype.Timestamptz{}
			params.Reason = "endpoint_unavailable"
			if !o.Sent {
				params.Reason = "transport_unconfirmed"
			}
		} else {
			params.Reason = "deadline"
			if store {
				params.State = "expired"
			}
		}
	}
	return params
}

// Cancel records a claimed delivery that no longer applies, unsent.
func Cancel(id uuid.UUID, attempts, round int32, now time.Time, reason string) sqlc.FinishAppDeliveryParams {
	return sqlc.FinishAppDeliveryParams{ID: id, Attempts: attempts, Round: round, NextAttemptAt: now, State: "cancelled", Reason: reason, FinishedAt: stamp(now), Now: now}
}

// Save records an attempt with its own short deadline, so a round's deadline cannot discard an outcome.
func Save(ctx context.Context, db sqlc.DBTX, params sqlc.FinishAppDeliveryParams) error {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return sqlc.New(db).FinishAppDelivery(saveCtx, params)
}

// Claim is what giving a claimed delivery back needs: the claim (ID, attempt and round it counted) and
// the state and lease the row had before it.
type Claim struct {
	ID              uuid.UUID
	Attempts, Round int32
	PriorState      string
	PriorLease      pgtype.Timestamptz
}

// Release gives claimed deliveries that were not sent back as they were before the claim (state, lease
// and attempt counts), in one statement, under the same bound as Save. Only their claim can: a row the
// lease already returned to another worker is left alone.
func Release(ctx context.Context, db sqlc.DBTX, now time.Time, claims []Claim) error {
	params := sqlc.ReleaseAppDeliveriesParams{Now: now, Ids: make([]uuid.UUID, 0, len(claims)), Attempts: make([]int32, 0, len(claims)), Rounds: make([]int32, 0, len(claims)),
		PriorStates: make([]string, 0, len(claims)), PriorLeases: make([]pgtype.Timestamptz, 0, len(claims))}
	for _, c := range claims {
		params.Ids, params.Attempts, params.Rounds = append(params.Ids, c.ID), append(params.Attempts, c.Attempts), append(params.Rounds, c.Round)
		params.PriorStates, params.PriorLeases = append(params.PriorStates, c.PriorState), append(params.PriorLeases, c.PriorLease)
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := sqlc.New(db).ReleaseAppDeliveries(saveCtx, params)
	return err
}

func (s *Service) concurrency() int {
	if s.Concurrency < 1 {
		return 4
	}
	return s.Concurrency
}

// claimedApplication is a claimed webhook delivery and its opened destination (dest is nil when it
// cannot be opened).
type claimedApplication struct {
	sqlc.ClaimApplicationDeliveriesRow
	dest *destination
}

// sends: the delivery will be sent (not cancelled, not refused before sending).
func (d claimedApplication) sends() bool { return d.Current && d.dest != nil }

// claimApplicationDeliveries is one claim, in q's transaction (READ COMMITTED): it waits for the claim
// in progress, if any, so its snapshot sees every delivery an earlier claim put in flight. The claim
// leaves out a pair with one in flight; without the wait two replicas' claims could share a snapshot
// and split a pair (SKIP LOCKED gives one its older delivery, the other its newer one).
func claimApplicationDeliveries(ctx context.Context, q *sqlc.Queries, params sqlc.ClaimApplicationDeliveriesParams) ([]sqlc.ClaimApplicationDeliveriesRow, error) {
	if err := q.LockApplicationDeliveryClaims(ctx); err != nil {
		return nil, err
	}
	return q.ClaimApplicationDeliveries(ctx, params)
}

// A sealed destination is not proof of a current grant. Check the client
// and registered authority from the same claim snapshot, including notices.
func (s *Service) destinationAllowed(d sqlc.ClaimApplicationDeliveriesRow, raw string) bool {
	if !d.ClientID.Valid {
		return true
	} // owner-managed webhook
	var m externalapp.Manifest
	return json.Unmarshal(d.Metadata, &m) == nil && m.ClientID == d.ClientID.String &&
		m.AcceptsWebhook(raw, s.AllowLoopback && os.Getenv("APP_ENV") == "development")
}

// Deliver is one sweep of webhooks' deliveries: batches in turns over (store, webhook) pairs until
// nothing is due or the budget is spent (Sweep).
func (s *Service) Deliver(ctx context.Context) error {
	q := sqlc.New(s.DB)
	now := s.Now().UTC()
	if s.pruneDue(now) {
		if err := q.PruneApplicationDeliveries(ctx, stamp(now.Add(-Retention))); err != nil {
			return err
		}
	}
	if err := q.ExpireApplicationDeliveries(ctx, sqlc.ExpireApplicationDeliveriesParams{Now: stamp(now), MaxAttempts: MaxAttempts}); err != nil {
		return err
	}
	claim := func(ctx context.Context, after Pair, limit int32, skip []uuid.UUID) ([]claimedApplication, error) {
		now := s.Now().UTC()
		tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
		if err != nil {
			return nil, err
		}
		defer tx.Rollback(context.WithoutCancel(ctx))
		rows, err := claimApplicationDeliveries(ctx, sqlc.New(tx), sqlc.ClaimApplicationDeliveriesParams{Now: now, AfterTarget: after.Target, SkipTargets: skip, PerPair: PerPair, Batch: limit, LeaseUntil: stamp(now.Add(Lease))})
		if err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		out := make([]claimedApplication, 0, len(rows))
		for _, d := range rows {
			c := claimedApplication{ClaimApplicationDeliveriesRow: d}
			if d.Current {
				if dest, err := openDestination(s.Sealing, d.ApplicationID, d.Config); err == nil && s.destinationAllowed(d, dest.URL) {
					c.dest = &dest
				}
			}
			out = append(out, c)
		}
		return out, nil
	}
	return Sweep(ctx, s.budget(), s.concurrency(), &s.cursor, Queue[claimedApplication]{
		Claim: claim,
		Pair:  func(d claimedApplication) Pair { return Pair{Store: d.StoreID, Target: d.ApplicationID} },
		Host: func(d claimedApplication) string {
			if !d.sends() {
				return ""
			}
			return HostOf(d.dest.URL)
		},
		Release: func(ctx context.Context, back []claimedApplication) error {
			claims := make([]Claim, 0, len(back))
			for _, d := range back {
				claims = append(claims, Claim{ID: d.ID, Attempts: d.Attempts, Round: d.Round, PriorState: d.PriorState, PriorLease: d.PriorLease})
			}
			return Release(ctx, s.DB, s.Now().UTC(), claims)
		},
		Work: func(ctx context.Context, d claimedApplication) (Outcome, error) {
			current, err := q.CheckApplicationSend(ctx, sqlc.CheckApplicationSendParams{ID: d.ID, ApplicationID: d.ApplicationID, Round: d.Round, Attempts: d.Attempts, Revision: d.Revision, LeaseUntil: d.LeaseUntil, Now: stamp(s.Now().UTC())})
			if errors.Is(err, pgx.ErrNoRows) {
				return Outcome{}, nil
			}
			if err != nil {
				return Outcome{}, err
			}
			var params sqlc.FinishAppDeliveryParams
			var o Outcome
			switch {
			case d.Topic == "app.uninstalled" && !s.Now().Before(d.DeadlineAt):
				// This sweep may have started before the notice expired.
				params = Cancel(d.ID, d.Attempts, d.Round, s.Now().UTC(), "deadline")
				params.State = "expired"
			case !d.Current || !current:
				// Paused, removed or reconfigured since it was queued.
				params = Cancel(d.ID, d.Attempts, d.Round, s.Now().UTC(), "grant_changed")
			default:
				o = Outcome{Refused: true}
				if d.dest != nil {
					o = Send(ctx, s.HTTP, s.AllowLoopback, s.Now(), Request{URL: d.dest.URL, Secret: d.dest.Secret, Topic: d.Topic, Event: d.EventID, Delivery: d.ID, Body: []byte(d.Body)})
				}
				params = Finish(d.ID, d.Attempts, d.Round, d.DeadlineAt, s.Now().UTC(), true, o)
			}
			return o, Save(ctx, s.DB, params)
		},
	})
}

func (s *Service) budget() time.Duration {
	if s.Budget <= 0 {
		return Budget
	}
	return s.Budget
}

func (s *Service) pruneDue(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.lastPrune.IsZero() && now.Sub(s.lastPrune) < pruneEvery && !now.Before(s.lastPrune) {
		return false
	}
	s.lastPrune = now
	return true
}
