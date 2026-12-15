package reviews

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"html"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/notifications"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
	nd "tabcommerce.io/domain/notifications"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/reviewtoken"
)

var (
	// ErrNotEligible: the order is not completed, or every product of it was reviewed already.
	ErrNotEligible = errors.New("this order has no product awaiting a review")
	// ErrLinkExpired: review links of an order work for 120 days after it was completed.
	ErrLinkExpired = errors.New("review links for this order have expired")
	// ErrNoStorefront: invitations link to the store's primary domain, which it does not have (or is paused).
	ErrNoStorefront = errors.New("the store has no live storefront domain for review links")
)

// invitationPageSize is how many orders one page of the invitation list holds (product-reviews.md
// "Invitation status").
const invitationPageSize = 25

// Invitation is an order's review invitation status for the merchant (product-reviews.md
// "Invitation status"). It carries what the list shows, never the customer's email or the binding.
type Invitation struct {
	OrderID     int64      `json:"order_id"`
	Number      string     `json:"number"`
	Customer    string     `json:"customer"`
	CompletedAt time.Time  `json:"completed_at"`
	Products    int        `json:"products" doc:"Products of the order that can be reviewed"`
	Reviewed    int        `json:"reviewed" doc:"Of those, reviewed already"`
	Status      string     `json:"status" enum:"not_sent,sending,sent,failed,unknown,unsubscribed"`
	SentAt      *time.Time `json:"sent_at,omitempty"`
	Resends     int        `json:"resends"`
	Reminder    string     `json:"reminder" enum:"none,sending,sent,failed,unknown,suppressed"`
	Next        string     `json:"next" enum:"send,resend,none" doc:"What sending now would do"`
	NextAt      *time.Time `json:"next_at,omitempty" doc:"When the next resend is allowed"`
}

type InvitationPage struct {
	Items []Invitation `json:"items"`
	Page  int          `json:"page"`
	Pages int          `json:"pages"`
	Total int          `json:"total"`
}

// invitationOrder is one of the store's orders as an invitation sees it (ReviewInvitationOrders).
type invitationOrder struct {
	model.Purchase
	// Invitable: the order has the billing email and the order key an invitation is bound to.
	Invitable bool `json:"invitable"`
	// Unsubscribed: the buyer used this purchase's unsubscribe link.
	Unsubscribed bool `json:"-"`
	// unsubscribe is the purchase's unsubscribe-only token: an opt-out is recorded under its hash.
	unsubscribe string
}

func (o invitationOrder) unsubscribeHash() []byte {
	sum := sha256.Sum256([]byte(o.unsubscribe))
	return sum[:]
}

func (s *Service) receipts(ctx context.Context, store uuid.UUID, bindings []string) (map[string]model.Delivery, error) {
	ids := []string{}
	for _, b := range bindings {
		ids = append(ids, model.Operations(store.String(), b)...)
	}
	out := map[string]model.Delivery{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := sqlc.New(s.deps.DB).ReviewDeliveryReceipts(ctx, ids)
	for _, r := range rows {
		out[r.OperationID] = model.Delivery{State: r.State, At: r.UpdatedAt}
	}
	return out, err
}

func (s *Service) now() time.Time {
	if s.deps.Now == nil {
		return time.Now()
	}
	return s.deps.Now()
}

func invitation(store uuid.UUID, o invitationOrder, receipts map[string]model.Delivery, now time.Time) Invitation {
	h := model.HistoryFrom(store.String(), o.Binding, receipts)
	out := Invitation{OrderID: o.OrderID, Number: o.Number, Customer: o.Name, CompletedAt: time.Unix(o.CompletedAt, 0).UTC(), Status: h.Status(), Resends: len(h.Resends), Reminder: "none"}
	if out.Number == "" {
		out.Number = strconv.FormatInt(o.OrderID, 10)
	}
	for _, i := range o.Items {
		if i.Published && i.ReviewsAllowed && i.Quantity > 0 {
			out.Products++
			if i.Review != nil {
				out.Reviewed++
			}
		}
	}
	if h.Invite.State != "" && h.Invite.State != "retry" {
		at := h.Invite.At
		out.SentAt = &at
	}
	switch h.Reminder.State {
	case "":
	case "retry":
		out.Reminder = "sending"
	case "accepted", "acknowledged":
		out.Reminder = "sent"
	default:
		out.Reminder = h.Reminder.State
	}
	if o.Unsubscribed {
		out.Status = "unsubscribed"
	}
	out.Next = "none"
	if out.Status != "unsubscribed" && o.Invitable && model.Reviewable(o.Purchase) && now.Before(out.CompletedAt.Add(model.LinkLifetime-24*time.Hour)) {
		kind, _, err := model.NextSend(h, now)
		var soon *model.TooSoonError
		switch {
		case err == nil && kind == model.KindInvite:
			out.Next = "send"
		case err == nil:
			out.Next = "resend"
		case errors.As(err, &soon):
			at := soon.RetryAt
			out.NextAt = &at
		}
	}
	return out
}

// reviewKey opens the store's review key, which seals review links and unsubscribe tokens.
func (s *Service) reviewKey(ctx context.Context, store uuid.UUID) ([]byte, error) {
	row, err := s.ensureKeys(ctx, store)
	if err != nil {
		return nil, err
	}
	return s.deps.Key.Open(row.AdminKey)
}

// purchases reads one page of the invitation list from the store's orders, or the one order named, and
// marks the purchases whose buyer unsubscribed. total counts the orders of the whole list.
func (s *Service) purchases(ctx context.Context, store uuid.UUID, key []byte, order int64, page int, now time.Time) ([]invitationOrder, int, error) {
	q := sqlc.New(s.deps.DB)
	row, err := q.ReviewInvitationOrders(ctx, sqlc.ReviewInvitationOrdersParams{SourceID: nativesource.ID(store), OrderID: order,
		WindowStart: pgtype.Timestamptz{Time: now.Add(-model.LinkLifetime), Valid: true}, SkipRows: int32((page - 1) * invitationPageSize), PageSize: invitationPageSize})
	if err != nil {
		return nil, 0, err
	}
	var orders []invitationOrder
	if err = json.Unmarshal(row.Items, &orders); err != nil {
		return nil, 0, err
	}
	hashes := make([][]byte, len(orders))
	for i := range orders {
		if orders[i].unsubscribe, err = reviewtoken.IssueUnsubscribe(key, store.String(), orders[i].OrderID, orders[i].Binding); err != nil {
			return nil, 0, err
		}
		hashes[i] = orders[i].unsubscribeHash()
	}
	if len(orders) == 0 {
		return orders, int(row.Total), nil
	}
	used, err := q.ReviewInvitationOptOuts(ctx, hashes)
	if err != nil {
		return nil, 0, err
	}
	opted := make(map[string]bool, len(used))
	for _, hash := range used {
		opted[string(hash)] = true
	}
	for i := range orders {
		orders[i].Unsubscribed = opted[string(hashes[i])]
	}
	return orders, int(row.Total), nil
}

// Invitations lists the store's completed orders of the last 120 days, newest first, with their
// invitation status.
func (s *Service) Invitations(ctx context.Context, store uuid.UUID, page int) (InvitationPage, error) {
	now := s.now()
	page = max(1, page)
	key, err := s.reviewKey(ctx, store)
	if err != nil {
		return InvitationPage{}, err
	}
	orders, total, err := s.purchases(ctx, store, key, 0, page, now)
	if err != nil {
		return InvitationPage{}, err
	}
	bindings := make([]string, 0, len(orders))
	for _, o := range orders {
		bindings = append(bindings, o.Binding)
	}
	receipts, err := s.receipts(ctx, store, bindings)
	if err != nil {
		return InvitationPage{}, err
	}
	result := InvitationPage{Items: make([]Invitation, 0, len(orders)), Page: page, Pages: (total + invitationPageSize - 1) / invitationPageSize, Total: total}
	for _, o := range orders {
		result.Items = append(result.Items, invitation(store, o, receipts, now))
	}
	return result, nil
}

// SendInvitation is the merchant's "send invitation" for one order: the first invitation (the very
// operation automation would send, so it is never sent twice) or a resend within the limits of
// domain/reviews.NextSend. The email goes out through the store's verified email provider, as the
// automatic one does from Jobs.
func (s *Service) SendInvitation(ctx context.Context, a audit.Actor, orderID int64) (Invitation, error) {
	inv, kind, err := s.sendInvitation(ctx, a.StoreID, orderID)
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "review.invitation_send", ResourceType: "order", ResourceID: strconv.FormatInt(orderID, 10), Request: map[string]any{"kind": kind}, After: map[string]any{"status": inv.Status, "resends": inv.Resends}}, err)
	return inv, err
}

func (s *Service) sendInvitation(ctx context.Context, store uuid.UUID, orderID int64) (Invitation, string, error) {
	now := s.now()
	key, err := s.reviewKey(ctx, store)
	if err != nil {
		return Invitation{}, "", err
	}
	orders, _, err := s.purchases(ctx, store, key, orderID, 1, now)
	if err != nil {
		return Invitation{}, "", err
	}
	if len(orders) != 1 || orders[0].OrderID != orderID {
		return Invitation{}, "", &adminerr.Error{Status: 404, Code: "order_not_found", Message: "Order not found."}
	}
	order := orders[0]
	if order.Unsubscribed {
		return Invitation{}, "", model.ErrUnsubscribed
	}
	if !order.Invitable || !model.Reviewable(order.Purchase) {
		return Invitation{}, "", ErrNotEligible
	}
	expires := time.Unix(order.CompletedAt, 0).Add(model.LinkLifetime)
	if !now.Before(expires.Add(-24 * time.Hour)) {
		return Invitation{}, "", ErrLinkExpired
	}
	q := sqlc.New(s.deps.DB)
	host, err := q.ReviewInvitationHost(ctx)
	if err != nil {
		return Invitation{}, "", err
	}
	if host.Host == "" || s.deps.IncludeServicePauses && (host.EdgePaused || host.BillingPaused) {
		return Invitation{}, "", ErrNoStorefront
	}
	receipts, err := s.receipts(ctx, store, []string{order.Binding})
	if err != nil {
		return Invitation{}, "", err
	}
	kind, n, err := model.NextSend(model.HistoryFrom(store.String(), order.Binding, receipts), now)
	if err != nil {
		return invitation(store, order, receipts, now), "", err
	}
	operation := model.InviteOperation(store.String(), order.Binding)
	if kind == model.KindResend {
		operation = model.ResendOperation(store.String(), order.Binding, n)
	}
	token, err := reviewtoken.Issue(key, reviewtoken.Claims{Store: store.String(), Order: order.OrderID, Binding: order.Binding, Expires: expires.Unix()})
	if err != nil {
		return Invitation{}, kind, err
	}
	mail, err := model.InvitationMail(kind, order.Purchase, operation, "https://"+host.Host, token)
	if err != nil {
		return Invitation{}, kind, err
	}
	if s.deps.Sender == nil {
		return Invitation{}, kind, errors.New("review email is unavailable")
	}
	provider, err := notifications.VerifiedProvider(ctx, q, s.deps.Key, store)
	if err != nil {
		return Invitation{}, kind, err
	}
	if provider.Provider == "" {
		return Invitation{}, kind, &adminerr.Error{Status: 409, Code: "email_provider_required", Message: notifications.ErrNoProvider.Error()}
	}
	state, err := q.ClaimReviewInvitationMail(ctx, sqlc.ClaimReviewInvitationMailParams{OperationID: operation, OrderID: order.OrderID, Customer: order.Name, UnsubscribeHash: order.unsubscribeHash()})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// Jobs' sweep or another request holds this operation or has finished it: answer what it left.
	case err != nil:
		return Invitation{}, kind, err
	case state == "unknown":
		sent := s.deliver(ctx, provider, order, mail)
		if err = q.FinishReviewInvitationMail(ctx, sqlc.FinishReviewInvitationMailParams{OperationID: operation, State: sent}); err != nil {
			return Invitation{}, kind, err
		}
	}
	if receipts, err = s.receipts(ctx, store, []string{order.Binding}); err != nil {
		return Invitation{}, kind, err
	}
	return invitation(store, order, receipts, now), kind, nil
}

// deliver sends one invitation email, the email Jobs sends for an automatic invitation, and answers its
// receipt state: accepted, failed, unknown, or retry when the provider was unreachable before it accepted
// anything (the next send continues the same operation).
func (s *Service) deliver(ctx context.Context, provider email.Config, order invitationOrder, m model.Mail) string {
	// Not needed to complete the purchase: a bounce or a complaint stops it (notifications.md "Bounces and complaints").
	if reason, err := nd.Suppressed(ctx, s.deps.DB, order.Email, false); err != nil {
		return "retry"
	} else if reason != "" {
		return "suppressed"
	}
	body := "<p>" + html.EscapeString(m.Message) + "</p><p><a href=\"" + html.EscapeString(m.URL) + "\">Review your purchase</a></p><p><a href=\"" + html.EscapeString(m.Unsubscribe) + "\">Unsubscribe</a></p>"
	msg := email.Message{Key: m.Key, From: provider.From, To: []string{order.Email}, Subject: m.Subject, HTML: body}
	if u, err := url.Parse(m.URL); err == nil && u.Scheme == "https" {
		msg.ListUnsubscribe = nd.OneClickURL(u.Host, order.unsubscribe)
		msg.ListUnsubscribePost = true
	}
	result, err := s.deps.Sender.Send(ctx, provider, msg)
	switch {
	case errors.Is(err, email.ErrTemporary):
		return "retry"
	case errors.Is(err, email.ErrConfiguration), result.Status == "failed":
		return "failed"
	case err == nil && result.Status == "accepted":
		return "accepted"
	default:
		return "unknown"
	}
}
