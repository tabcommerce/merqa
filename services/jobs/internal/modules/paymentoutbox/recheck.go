package paymentoutbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/domain/commerce/pricing"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// RecheckClient accepts only a numeric loopback address, never a URL from an event.
func RecheckClient(address string, db *pgxpool.Pool) (func(context.Context, Args, string) error, error) {
	if address == "" {
		address = "127.0.0.1:8094"
	}
	a, err := netip.ParseAddrPort(address)
	if err != nil || !a.Addr().IsLoopback() || a.Port() == 0 {
		return nil, errors.New("invalid payments recheck address")
	}
	q := sqlc.New(db)
	c := http.Client{Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, ref Args, wake string) error {
		post := func(body []byte) (*http.Response, error) {
			r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+a.String()+"/internal/jobs/refund-recheck", bytes.NewReader(body))
			if err != nil {
				return nil, err
			}
			r.Header.Set("Authorization", "Bearer "+wake)
			r.Header.Set("Content-Type", "application/json")
			return c.Do(r)
		}
		hash := sha256.Sum256([]byte(wake))
		args := sqlc.ApplyNativeRefundParams{EventID: ref.EventID, Digest: ref.Digest, WakeHash: hash[:]}
		var witness *checkoutwire.RefundWitness
		var hold *checkoutwire.HoldWitness
		err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			q := sqlc.New(tx)
			result, err := q.ApplyNativeRefund(ctx, args)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(result.Response, &witness); err != nil {
				return err
			}
			if err := recordRefundDiscounts(ctx, q, witness.Order); err != nil {
				return err
			}
			return platformevents.Publish(ctx, tx, "inventory.changed", 0, result.Owners...)
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if errors.Is(err, pgx.ErrNoRows) {
			_, err = q.OriginalHoldProjection(ctx, sqlc.OriginalHoldProjectionParams(args))
			if err == nil {
				body, err := json.Marshal(struct {
					Args
					Authorize bool `json:"authorize_hold_write"`
				}{ref, true})
				if err != nil {
					return err
				}
				res, err := post(body)
				if err != nil {
					return err
				}
				defer res.Body.Close()
				var permit checkoutwire.HoldPermit
				if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 512)).Decode(&permit) != nil || uuid.Validate(permit.Wake) != nil || permit.Wake == wake || (permit.Policy != "post_original" && permit.Policy != "retain_dispute") {
					return errors.New("hold write was not authorized")
				}
				wake = permit.Wake
				hash = sha256.Sum256([]byte(wake))
				raw, err := q.ApplyNativeHold(ctx, sqlc.ApplyNativeHoldParams{EventID: ref.EventID, Digest: ref.Digest, WakeHash: hash[:], Retain: permit.Policy == "retain_dispute"})
				// An intervening order edit can invalidate the reserved
				// version. Return the exchanged wake without a witness so
				// Payments can reserve the current version for the next try.
				switch {
				case errors.Is(err, pgx.ErrNoRows):
				case err != nil:
					return err
				default:
					if err = json.Unmarshal(raw, &hold); err != nil {
						return err
					}
				}
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		body, err := json.Marshal(struct {
			Args
			Projection *checkoutwire.RefundWitness `json:"projection,omitempty"`
			Hold       *checkoutwire.HoldWitness   `json:"hold,omitempty"`
		}{ref, witness, hold})
		if err != nil {
			return err
		}
		res, err := post(body)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode == http.StatusNoContent {
			return nil
		}
		// Only payments' own "not yet" carries a provider's wait, in whole seconds.
		if seconds, err := strconv.ParseInt(res.Header.Get("Retry-After"), 10, 32); err == nil && seconds > 0 && res.StatusCode == http.StatusServiceUnavailable {
			return RetryAfter(time.Duration(seconds) * time.Second)
		}
		return errors.New("refund recheck not complete")
	}, nil
}

// The receipt projection above and its allocation history commit together.
func recordRefundDiscounts(ctx context.Context, q *sqlc.Queries, order int64) error {
	rows, err := q.RefundDiscountBasis(ctx, order)
	if err != nil || len(rows) == 0 {
		return err
	}
	basis := make([]pricing.DiscountRefundBasis, len(rows))
	for i, r := range rows {
		basis[i] = pricing.DiscountRefundBasis{LineID: r.LineID, DiscountID: r.DiscountID, AmountMinor: r.AmountMinor, RefundedMinor: r.RefundedMinor, PaidMinor: r.PaidMinor, RefundedMinorPaid: r.RefundedMinorPaid}
	}
	updates, err := pricing.DiscountRefundUpdates(basis, rows[0].FullRefund)
	if err != nil || len(updates) == 0 {
		return err
	}
	batch, err := json.Marshal(updates)
	if err != nil {
		return err
	}
	return q.SetDiscountRefunds(ctx, batch)
}
