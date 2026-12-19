package replenishment

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	domain "tabcommerce.io/domain/commerce/replenishment"
	"tabcommerce.io/domain/notifications"
	"tabcommerce.io/domain/payments"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/email"
)

type Worker struct {
	DB      *pgxpool.Pool
	Renewal domain.Renewal
	Key     ed25519.PrivateKey
	Send    func(context.Context, Notice) (string, error)
	Wake    func(context.Context)
}

type Notice struct {
	Key                    uuid.UUID
	To, Host, Kind, Reason string
	Item, Destination      string
	Due                    time.Time
	Quantity               int64
	Quote                  domain.Quote
}

type noticeQuote struct {
	domain.Quote
	Recipient [32]byte `json:"recipient_digest"`
}

func reject(p domain.Quote, a sqlc.CommerceRecurringAuthorization, notice *domain.Quote) string {
	if p.Currency != "USD" || p.Unit <= 0 || p.Total <= 0 || p.Tax < 0 || p.Shipping < 0 || p.Unit > a.UnitCap || p.Total > a.TotalCap || p.Shipping > a.ShippingCap {
		return "cap_exceeded"
	}
	if notice != nil && (p.Currency != notice.Currency || p.Unit > notice.Unit || p.Tax > notice.Tax || p.Total > notice.Total || p.Shipping > notice.Shipping) {
		return "quote_changed"
	}
	return ""
}

func following(c sqlc.CommercePurchaseContract, due time.Time) (time.Time, error) {
	zone, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return time.Time{}, err
	}
	y, m, d := due.In(zone).Date()
	wall := time.Date(y, m, d+int(c.Weeks)*7, 0, 0, 0, 0, time.UTC).Add(time.Duration(c.LocalTime.Microseconds) * time.Microsecond)
	return domain.Resolve(wall, zone), nil
}

func timestamp(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: !t.IsZero()}
}

func (w *Worker) Sweep(ctx context.Context) error {
	if err := sqlc.New(w.DB).ScheduleRenewals(ctx); err != nil {
		return err
	}
	for range 32 {
		more, err := w.step(ctx)
		if err != nil || !more {
			return err
		}
	}
	return nil
}

func (w *Worker) step(ctx context.Context) (bool, error) {
	var item sqlc.ClaimRenewalRow
	var msg Notice
	var lease uuid.UUID
	var wake, claimed bool
	err := pgx.BeginFunc(ctx, w.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.ClaimRenewal(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		item = row
		claimed = true
		c, y, a := row.CommercePurchaseContract, row.CommercePurchaseCycle, row.CommerceRecurringAuthorization
		now := row.DbNow.Time
		result := sqlc.ResolveRenewalParams{Contract: c.ID, Seq: y.Cycle, ContractState: c.Status, NextDue: c.NextDueAt, State: "blocked", Kind: "attention"}
		block := func(reason string) error {
			result.Reason = reason
			result.Block = reason
			return q.ResolveRenewal(ctx, result)
		}
		retire := func() error {
			return q.RetireRenewalCheck(ctx, sqlc.RetireRenewalCheckParams{ContractID: c.ID, Cycle: y.Cycle})
		}
		if y.Status == "paid" {
			if c.Status != "active" || !c.NextDueAt.Valid || c.NextDueAt.Time.After(y.DueAt) || c.BlockReason != "" {
				return retire()
			}
			next, err := following(c, y.DueAt)
			if err != nil {
				return err
			}
			return q.AdvancePaidRenewal(ctx, sqlc.AdvancePaidRenewalParams{Contract: c.ID, Seq: y.Cycle, NextDue: timestamp(next)})
		}
		if c.Status != "active" || (y.Status != "blocked" && c.Version != y.ContractVersion) || c.AuthorizationVersion != y.AuthorizationVersion || !c.NextDueAt.Valid || !c.NextDueAt.Time.Equal(y.DueAt) {
			return retire()
		}
		if y.Status == "pending" {
			return block("missed_window")
		}
		if row.Frozen || a.RevokedAt.Valid || w.Renewal == nil {
			return block("unavailable")
		}
		if y.Status == "blocked" {
			return w.shortage(ctx, tx, row, result)
		}
		if now.After(y.DueAt.Add(6 * time.Hour)) {
			return block("missed_window")
		}
		if !row.Notices {
			return block("notice_failed")
		}
		if y.Status == "scheduled" && now.After(y.DueAt.Add(-72*time.Hour)) {
			return block("notice_late")
		}
		suppressed, err := notifications.Suppressed(ctx, tx, row.Recipient, false)
		if err != nil {
			return err
		}
		if suppressed != "" || notifications.SuppressionAddress(row.Recipient) == "" {
			return block("notice_suppressed")
		}
		digest := sha256.Sum256([]byte(row.Recipient))
		var notice *domain.Quote
		if y.Status == "notified" {
			var saved noticeQuote
			if !y.NoticeAt.Valid || y.NoticeAt.Time.After(y.DueAt.Add(-72*time.Hour)) || y.NoticeReceipt.String == "" || json.Unmarshal(y.NoticeQuote, &saved) != nil || saved.Recipient != digest {
				return block("notice_failed")
			}
			if !row.Charging || len(w.Key) != ed25519.PrivateKeySize || now.Before(y.DueAt) {
				return block("charging_stopped")
			}
			notice = &saved.Quote
		}
		var res domain.Result
		var reason string
		// Rechecking with the stock locks can change the quote. Discard all order
		// writes on mismatch while committing the block in the outer transaction.
		err = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			var e error
			res, e = w.Renewal(ctx, sp, c.ID, y.Cycle, notice != nil)
			if e != nil {
				return e
			}
			reason = reject(res.Quote, a, notice)
			if reason != "" {
				return domain.ErrUnavailable
			}
			return nil
		})
		if errors.Is(err, domain.ErrStock) {
			result.Recheck = timestamp(y.DueAt.Add(24 * time.Hour))
			return block("shortage")
		}
		if reason != "" {
			return block(reason)
		}
		if errors.Is(err, domain.ErrUnavailable) {
			return block("unavailable")
		}
		if err != nil {
			return err
		}
		if notice == nil {
			saved := noticeQuote{res.Quote, digest}
			if len(y.NoticeQuote) > 0 {
				var old noticeQuote
				if json.Unmarshal(y.NoticeQuote, &old) != nil || old != saved {
					return block("quote_changed")
				}
			}
			raw, err := json.Marshal(saved)
			if err != nil {
				return err
			}
			z, err := time.LoadLocation(c.Timezone)
			if err != nil {
				return block("unavailable")
			}
			lease = uuid.New()
			msg = Notice{Key: uuid.NewSHA1(c.ID, []byte("notice/"+y.DueAt.UTC().Format(time.RFC3339Nano)+"/"+y.CreatedAt.UTC().Format(time.RFC3339Nano))), To: row.Recipient, Host: row.Host, Item: row.Item, Destination: row.Destination, Due: y.DueAt.In(z), Quote: res.Quote, Quantity: c.Quantity}
			return q.LeaseRenewalNotice(ctx, sqlc.LeaseRenewalNoticeParams{Contract: c.ID, Seq: y.Cycle, Lease: lease, Quote: raw})
		}
		raw, err := json.Marshal(res.Quote)
		if err != nil {
			return err
		}
		intent, err := payments.SignRenewal(w.Key, res.Intent, c.ID, y.Cycle, c.Version, c.AuthorizationVersion, res.Order, raw, y.DueAt)
		if err != nil {
			return err
		}
		wake = true
		return q.RenewalPayment(ctx, sqlc.RenewalPaymentParams{Contract: c.ID, Seq: y.Cycle, Quote: raw, Intent: intent, Purchase: res.Order, Checkout: res.Checkout.String()})
	})
	if err != nil {
		return false, err
	}
	if wake && w.Wake != nil {
		w.Wake(ctx)
	}
	if lease == uuid.Nil {
		return claimed, nil
	}
	var receipt string
	if w.Send != nil {
		receipt, err = w.Send(ctx, msg)
		// Leave the scheduled cycle under its five-minute lease. The next
		// sweep still enforces the notice deadline and matching quote.
		if errors.Is(err, email.ErrTemporary) {
			return true, nil
		}
	}
	q := sqlc.New(w.DB)
	y := item.CommercePurchaseCycle
	if err == nil && strings.TrimSpace(receipt) != "" && len(receipt) <= 512 {
		n, err := q.ConfirmRenewalNotice(ctx, sqlc.ConfirmRenewalNoticeParams{Contract: y.ContractID, Seq: y.Cycle, Lease: lease, Receipt: receipt, Recipient: msg.To})
		if err != nil || n == 1 {
			return true, err
		}
	}
	return true, q.RejectRenewalNotice(ctx, sqlc.RejectRenewalNoticeParams{Contract: y.ContractID, Seq: y.Cycle, Lease: lease})
}

func (w *Worker) shortage(ctx context.Context, tx pgx.Tx, row sqlc.ClaimRenewalRow, out sqlc.ResolveRenewalParams) error {
	c, y := row.CommercePurchaseContract, row.CommercePurchaseCycle
	q := sqlc.New(tx)
	end := y.DueAt.Add(72 * time.Hour)
	if row.DbNow.Time.Before(end) {
		_, err := w.Renewal(ctx, tx, c.ID, y.Cycle, false)
		out.Recheck = timestamp(end)
		out.Block = "stock_available"
		if errors.Is(err, domain.ErrStock) || errors.Is(err, domain.ErrUnavailable) {
			out.Block = "shortage"
			out.Kind = ""
		} else if err != nil {
			return err
		}
		out.Reason = out.Block
		return q.ResolveRenewal(ctx, out)
	}
	if y.BlockReason == "shortage" {
		_, err := w.Renewal(ctx, tx, c.ID, y.Cycle, false)
		if err != nil && !errors.Is(err, domain.ErrStock) && !errors.Is(err, domain.ErrUnavailable) {
			return err
		}
	}
	next, err := following(c, y.DueAt)
	if err != nil {
		return err
	}
	out.Kind = "skipped"
	out.State = "skipped"
	out.Reason = "shortage"
	out.NextDue = timestamp(next)
	if row.PriorShortage {
		out.Kind = "paused"
		out.ContractState = "paused"
		out.Block = "shortage"
		out.NextDue = pgtype.Timestamptz{}
	}
	return q.ResolveRenewal(ctx, out)
}
