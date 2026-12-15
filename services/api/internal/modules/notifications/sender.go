package notifications

import (
	"context"
	"errors"
	"net/mail"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	domain "tabcommerce.io/domain/notifications"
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
func (s *Service) InvoicePreview(ctx context.Context, store uuid.UUID, id int64, message string) (domain.Rendered, error) {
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
	live["custom_message"] = message
	return domain.Render(ctx, template, live)
}
