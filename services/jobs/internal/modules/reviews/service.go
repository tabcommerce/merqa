// Package reviews schedules purchase invitations in Go and reconciles opaque delivery receipts.
package reviews

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"html"
	"net/url"
	nd "tabcommerce.io/domain/notifications"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/jobs/internal/modules/notifications"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/reviewtoken"
	"tabcommerce.io/platform/sealedbox"
	"time"
)

type Service struct {
	DB                   *pgxpool.Pool
	Key                  *sealedbox.PrivateKey
	Sender               *email.Client
	sendMail             func(context.Context, uuid.UUID, string, string, model.Mail) (string, error)
	Now                  func() time.Time
	Scheme               string
	IncludeServicePauses bool
}

func (s *Service) Run(ctx context.Context, target uuid.UUID) error {
	q := sqlc.New(s.DB)
	if err := q.ExpireReviewRetries(ctx, pgtype.Timestamptz{Time: s.Now(), Valid: true}); err != nil {
		return err
	}
	settings, err := q.GetReviewSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	policy := model.InvitationPolicy{Enabled: settings.Enabled, DelayDays: settings.DelayDays, ReminderDays: settings.ReminderDays, Version: settings.Version, EnabledAt: max(int64(0), settings.EnabledAt.Unix())}
	return s.runInvitations(ctx, target, settings, policy)
}

func (s *Service) runInvitations(ctx context.Context, target uuid.UUID, settings sqlc.ReviewSetting, policy model.InvitationPolicy) error {
	q := sqlc.New(s.DB)
	// Automatic invitations and the reminder are independent: a store that only sends invitations
	// by hand still gets its reminders (product-reviews.md "Invitations, resends and reminders").
	w := windows(policy, s.Now())
	if !w.invites && !w.reminders {
		return nil
	}
	host, err := q.ReviewStoreHost(ctx)
	if err != nil {
		return err
	}
	if host.Host == "" || s.IncludeServicePauses && (host.EdgePaused || host.BillingPaused) {
		return nil
	}
	key, err := s.Key.Open(settings.AdminKey)
	if err != nil {
		return err
	}
	page := int(settings.ScanPage)
	after, before := w.scan()
	if before < after {
		return nil
	}
	// Bounded pagination resumes durably. Every cycle restarts so late completion is picked up.
	for batch := 0; batch < 5; batch++ {
		items, err := s.purchases(ctx, target, after, before, page)
		if err != nil {
			return err
		}
		if err = s.deliverPage(ctx, target, key, s.Scheme+"://"+host.Host, w, items); err != nil {
			return err
		}
		page++
		done := len(items) < purchasePageSize
		if done {
			page = 1
		}
		if err = s.advance(ctx, target, page); err != nil {
			return err
		}
		if done {
			break
		}
	}
	return nil
}

// window is what one sweep may send: first invitations for orders completed between inviteAfter and
// inviteBefore, and reminders for orders whose links still work (completed after reminderAfter).
type window struct {
	now                                   time.Time
	invites, reminders                    bool
	reminderDays                          int32
	inviteAfter, inviteBefore, remindFrom int64
}

func windows(policy model.InvitationPolicy, now time.Time) window {
	horizon := now.Add(-model.LinkLifetime + 24*time.Hour).Unix()
	w := window{now: now, invites: policy.Enabled, reminders: policy.ReminderDays > 0, reminderDays: policy.ReminderDays, remindFrom: horizon}
	w.inviteBefore = now.Add(-time.Duration(policy.DelayDays) * 24 * time.Hour).Unix()
	w.inviteAfter = max(policy.EnabledAt, horizon)
	if w.invites && w.inviteBefore < w.inviteAfter {
		w.invites = false
	}
	return w
}

// scan is the completion range of the orders to read.
func (w window) scan() (int64, int64) {
	after, before := int64(1<<62), int64(0)
	if w.invites {
		after, before = w.inviteAfter, w.inviteBefore
	}
	if w.reminders {
		after = min(after, w.remindFrom)
		before = max(before, w.now.Add(-time.Duration(w.reminderDays)*24*time.Hour).Unix())
	}
	return after, before
}

func (s *Service) advance(ctx context.Context, target uuid.UUID, page int) error {
	return sqlc.New(s.DB).SetReviewScanPage(ctx, int32(page))
}
func (s *Service) deliverPage(ctx context.Context, target uuid.UUID, key []byte, origin string, w window, purchases []model.Purchase) error {
	store := target.String()
	candidates := []model.Purchase{}
	operations := []string{}
	for _, p := range purchases {
		if !model.Reviewable(p) || p.CompletedAt < min(w.inviteAfter, w.remindFrom) {
			continue
		}
		candidates = append(candidates, p)
		operations = append(operations, model.Operations(store, p.Binding)...)
	}
	if len(candidates) == 0 {
		return nil
	}
	q := sqlc.New(s.DB)
	rows, err := q.ReviewDeliveryReceipts(ctx, operations)
	if err != nil {
		return err
	}
	receipts := map[string]model.Delivery{}
	for _, r := range rows {
		receipts[r.OperationID] = model.Delivery{State: r.State, At: r.UpdatedAt}
	}
	type invitation struct {
		recipient, unsub string
		message          model.Mail
	}
	mails := map[string]invitation{}
	ids := []string{}
	hashes := []string{}
	orderIDs := []int64{}
	customers := []string{}
	for _, p := range candidates {
		h := model.HistoryFrom(store, p.Binding, receipts)
		kind, operation := "", ""
		switch {
		case w.invites && p.CompletedAt >= w.inviteAfter && p.CompletedAt <= w.inviteBefore && (h.Invite.State == "" || h.Invite.State == "retry"):
			kind, operation = model.KindInvite, model.InviteOperation(store, p.Binding)
		case w.reminders && p.CompletedAt >= w.remindFrom && model.ReminderDue(h, w.reminderDays, w.now):
			kind, operation = model.KindReminder, model.ReminderOperation(store, p.Binding)
		default:
			continue
		}
		// Stable expiry and payload preserve identity across retries and policy edits.
		token, err := reviewtoken.Issue(key, reviewtoken.Claims{Store: store, Order: p.OrderID, Binding: p.Binding, Expires: p.CompletedAt + int64(model.LinkLifetime/time.Second)})
		if err != nil {
			return err
		}
		mail, err := model.InvitationMail(kind, p, operation, origin, token)
		if err != nil {
			return err
		}
		unsub, err := reviewtoken.IssueUnsubscribe(key, store, p.OrderID, p.Binding)
		if err != nil {
			return err
		}
		sum := sha256.Sum256([]byte(unsub))
		orderIDs = append(orderIDs, p.OrderID)
		customers = append(customers, p.Name)
		ids = append(ids, operation)
		hashes = append(hashes, hex.EncodeToString(sum[:]))
		mails[operation] = invitation{p.Email, unsub, mail}
	}
	if len(ids) == 0 {
		return nil
	}
	send := s.sendMail
	if send == nil {
		cfg, err := notifications.Provider(ctx, q, s.Key, target)
		if err != nil {
			return err
		}
		if cfg.Provider == "" {
			return errors.New("review email provider unavailable")
		}
		send = func(ctx context.Context, _ uuid.UUID, to, unsub string, m model.Mail) (string, error) {
			return s.send(ctx, cfg, to, unsub, m)
		}
	}
	claims, err := q.ClaimInvitationMail(ctx, sqlc.ClaimInvitationMailParams{Operations: ids, Hashes: hashes, OrderIds: orderIDs, Customers: customers})
	if err != nil {
		return err
	}
	ids = ids[:0]
	states := []string{}
	var failures error
	for _, c := range claims {
		if c.State == "suppressed" {
			continue
		}
		m := mails[c.OperationID]
		// A review invitation is not needed to complete the purchase: a bounce or a complaint stops it
		// (notifications.md "Bounces and complaints"), like an unsubscribe.
		state := "suppressed"
		reason, err := nd.Suppressed(ctx, s.DB, m.recipient, false)
		if err != nil {
			state = "retry" // Claimed again on the next run.
		} else if reason == "" {
			state, err = send(ctx, target, m.recipient, m.unsub, m.message)
		}
		failures = errors.Join(failures, err)
		ids = append(ids, c.OperationID)
		states = append(states, state)
	}
	err = q.FinishInvitationMail(ctx, sqlc.FinishInvitationMailParams{Operations: ids, States: states})
	return errors.Join(failures, err)
}

func (s *Service) send(ctx context.Context, cfg email.Config, to, unsub string, m model.Mail) (string, error) {
	u, err := url.Parse(m.URL)
	if err != nil {
		return "failed", err
	}
	body := "<p>" + html.EscapeString(m.Message) + "</p><p><a href=\"" + html.EscapeString(m.URL) + "\">Review your purchase</a></p><p><a href=\"" + html.EscapeString(m.Unsubscribe) + "\">Unsubscribe</a></p>"
	msg := email.Message{Key: m.Key, From: cfg.From, To: []string{to}, Subject: m.Subject, HTML: body}
	if u.Scheme == "https" {
		msg.ListUnsubscribe = nd.OneClickURL(u.Host, unsub)
		msg.ListUnsubscribePost = true
	}
	r, err := s.Sender.Send(ctx, cfg, msg)
	switch {
	case errors.Is(err, email.ErrTemporary):
		return "retry", err
	case errors.Is(err, email.ErrConfiguration), r.Status == "failed":
		return "failed", nil
	case err == nil && r.Status == "accepted":
		return "accepted", nil
	default:
		return "unknown", nil
	}
}
