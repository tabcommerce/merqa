package notifications

import (
	"context"
	"errors"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/net/html"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/email"
)

// ErrNoProvider: the store has no verified provider, so the platform cannot send a manual email
// (notifications.md "Provider").
var ErrNoProvider = errors.New("set up email in Settings › Notifications first")

// Sender says whether the store can send now, the From shown read-only, and the acting staff
// member's email (Bcc and "send to yourself", order-operations.md "Collecting payment").
type Sender struct {
	Ready      bool   `json:"ready"`
	From       string `json:"from"`
	StaffEmail string `json:"staff_email"`
}

// Sender reads the provider, whose From is the store's sender, and the staff member.
func (s *Service) Sender(ctx context.Context, store, user uuid.UUID) (Sender, error) {
	st, err := s.config(ctx, store)
	if err != nil {
		return Sender{}, err
	}
	return s.sender(ctx, st, user)
}

func (s *Service) sender(ctx context.Context, st settings, user uuid.UUID) (Sender, error) {
	out := Sender{Ready: st.verified, From: st.cfg.From}
	if user != uuid.Nil {
		u, err := sqlc.New(s.deps.DB).GetUser(ctx, user)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Sender{}, err
		}
		out.StaffEmail = u.Email
	}
	return out, nil
}

// BccAllowed is the set a Send invoice Bcc may use: the store's sender address and the acting staff member.
func (s Sender) BccAllowed(address string) bool {
	if address == "" {
		return false
	}
	if address == s.StaffEmail {
		return true
	}
	from, err := mail.ParseAddress(s.From)
	return err == nil && from.Address == address
}

// InvoicePreview renders the store's customer_invoice for the order, with the custom message, as it
// would be sent now. Nothing is sent or stored.
func (s *Service) InvoicePreview(ctx context.Context, store uuid.UUID, id int64, message, paymentURL string) (domain.Rendered, error) {
	live, _, err := s.testContext(ctx, store, "customer_invoice", strconv.FormatInt(id, 10))
	if err != nil {
		return domain.Rendered{}, err
	}
	order, _ := live["order"].(map[string]any)
	locale, _ := order["locale"].(string)
	template, _, err := s.orderLetter(ctx, store, "customer_invoice", locale)
	if err != nil {
		return domain.Rendered{}, err
	}
	if !template.Enabled {
		return domain.Rendered{}, ErrInvoiceTemplate
	}
	order["needs_payment"], order["payment_url"] = true, paymentURL
	live["custom_message"] = message
	rendered, err := domain.Render(ctx, template, live)
	if err == nil && paymentURL != "" && !hasPaymentLink(rendered.HTML, paymentURL) {
		return domain.Rendered{}, ErrInvoiceTemplate
	}
	return rendered, err
}

var ErrInvoiceTemplate = errors.New("enable the invoice template and include the order payment link")

func hasPaymentLink(body, link string) bool {
	tokens := html.NewTokenizer(strings.NewReader(body))
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return false
		case html.StartTagToken:
			tag := tokens.Token()
			if tag.Data == "a" {
				for _, attr := range tag.Attr {
					if attr.Key == "href" && attr.Val == link {
						return true
					}
				}
			}
		}
	}
}

// OrderMailSender holds the same verified configuration used to authorize Bcc.
// Reading managed settings and submitting the message both require unlocked I/O.
type OrderMailSender struct {
	Sender
	cfg      email.Config
	service  *Service
	revision int64
}

func (s *Service) OrderMailSender(ctx context.Context, store, user uuid.UUID) (OrderMailSender, error) {
	if s == nil || s.deps.Sender == nil {
		return OrderMailSender{}, ErrNoProvider
	}
	st, err := s.config(ctx, store)
	if err != nil {
		return OrderMailSender{}, err
	}
	if !st.verified {
		return OrderMailSender{}, ErrNoProvider
	}
	sender, err := s.sender(ctx, st, user)
	if err != nil {
		return OrderMailSender{}, err
	}
	return OrderMailSender{Sender: sender, cfg: st.cfg, service: s, revision: st.revision}, nil
}

// Claim repeats the revision check with local SQL only. If the sender
// changed while the letter was being prepared, roll back placement.
func (s OrderMailSender) Claim(ctx context.Context, q *sqlc.Queries, id int64, key uuid.UUID, template string) error {
	reason := "resend_sending"
	if template == "customer_invoice" {
		reason = "invoice_sending"
	}
	n, err := q.AdminClaimOrderMail(ctx, sqlc.AdminClaimOrderMailParams{Template: template, Reason: reason, EventID: key, OrderID: id, Provider: s.cfg.Provider, Revision: s.revision})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrNoProvider
	}
	return nil
}

func (s OrderMailSender) Send(ctx context.Context, key uuid.UUID, to string, bcc []string, letter domain.Rendered) email.Result {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	result, err := s.service.deps.Sender.Send(ctx, s.cfg, email.Message{Transactional: true, Key: key.String(), From: s.From, To: []string{to}, Bcc: bcc, Subject: letter.Subject, HTML: letter.HTML})
	switch {
	case errors.Is(err, email.ErrTemporary), errors.Is(err, email.ErrConfiguration), errors.Is(err, email.ErrSuppressed), result.Status == "failed":
		result.Status = "failed"
	case err != nil || result.Status != "accepted":
		result.Status = "unknown"
	}
	return result
}
