package notifications

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/email"
)

// ResendWebhookPath is where the store's Resend account posts its email events, on the Admin host
// (notifications.md "Bounces and complaints").
const ResendWebhookPath = "/api/hooks/resend"

// ErrSuppressionNotFound: the address is not on the suppression list.
var ErrSuppressionNotFound = errors.New("this address is not on the suppression list")

// Suppression is one address the provider reported, as Admin reads it.
type Suppression struct {
	Address   string    `json:"address"`
	Reason    string    `json:"reason" enum:"bounced,complained" doc:"bounced: a permanent bounce, no mail is sent. complained: a spam complaint, only transactional mail is sent."`
	Detail    string    `json:"detail" doc:"The provider's bounce classification, when it gave one."`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// EmailFeedback is the webhook's state and the suppression list.
type EmailFeedback struct {
	WebhookConfigured bool          `json:"webhook_configured" doc:"A signing secret is saved; events signed with it are accepted."`
	WebhookPath       string        `json:"webhook_path" doc:"Path of the endpoint on this Admin host to enter in Resend, for email.bounced and email.complained."`
	LastEventAt       *time.Time    `json:"last_event_at,omitempty" doc:"When the endpoint last accepted a signed event."`
	Suppressions      []Suppression `json:"suppressions" doc:"Up to 200 addresses, the most recently reported first."`
	Total             int64         `json:"total" doc:"How many addresses match the search (all of them without one); suppressions lists at most 200."`
}

// EmailFeedbackWebhookInput saves (or, empty, removes) the webhook's signing secret. It is write-only.
type EmailFeedbackWebhookInput struct {
	Secret string `json:"secret" maxLength:"200" doc:"The signing secret Resend shows for the webhook (whsec_…). Empty removes it."`
}

func (s *Service) EmailFeedback(ctx context.Context, _ uuid.UUID, search string) (EmailFeedback, error) {

	q := sqlc.New(s.deps.DB)
	out := EmailFeedback{WebhookPath: ResendWebhookPath, Suppressions: []Suppression{}}
	row, err := q.GetEmailFeedbackSettings(ctx)
	switch {
	case err == nil:
		out.WebhookConfigured = true
		if row.LastEventAt.Valid {
			at := row.LastEventAt.Time
			out.LastEventAt = &at
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return EmailFeedback{}, err
	}
	if email.Managed() {
		// Keep pre-migration suppressions visible without exposing dormant webhook settings.
		out.WebhookConfigured = false
		out.WebhookPath = ""
		out.LastEventAt = nil
	}
	rows, err := q.ListEmailSuppressions(ctx, search)
	if err != nil {
		return EmailFeedback{}, err
	}
	for _, r := range rows {
		out.Suppressions = append(out.Suppressions, Suppression(r))
	}
	out.Total, err = q.CountEmailSuppressions(ctx, search)
	return out, err
}

func (s *Service) SaveEmailFeedbackWebhook(ctx context.Context, store uuid.UUID, in EmailFeedbackWebhookInput) (EmailFeedback, error) {
	if email.Managed() {
		return EmailFeedback{}, ErrManaged
	}
	q := sqlc.New(s.deps.DB)
	if in.Secret == "" {
		if err := q.DeleteEmailFeedbackSettings(ctx); err != nil {
			return EmailFeedback{}, err
		}
		return s.EmailFeedback(ctx, store, "")
	}
	if err := email.ValidResendWebhookSecret(in.Secret); err != nil {
		return EmailFeedback{}, errors.Join(ErrInvalid, err)
	}
	if s.deps.Key == nil {
		return EmailFeedback{}, errors.New("email configuration key unavailable")
	}
	sealed, err := s.deps.Key.Public().Seal([]byte(in.Secret))
	if err != nil {
		return EmailFeedback{}, err
	}
	if err = q.SaveEmailFeedbackSecret(ctx, sealed); err != nil {
		return EmailFeedback{}, err
	}
	return s.EmailFeedback(ctx, store, "")
}

// RemoveSuppression lets the store send to the address again, for example after the customer fixed it.
func (s *Service) RemoveSuppression(ctx context.Context, _ uuid.UUID, address string) error {
	key := domain.SuppressionAddress(address)
	if key == "" {
		return ErrSuppressionNotFound
	}
	n, err := sqlc.New(s.deps.DB).DeleteEmailSuppression(ctx, key)
	if err == nil && n == 0 {
		err = ErrSuppressionNotFound
	}
	return err
}

// maxWebhookBody bounds a provider event; Resend's are a few kilobytes.
const maxWebhookBody = 64 << 10

// ResendWebhook receives the store's Resend email events: it verifies the signature with the saved
// secret, lists the recipients of a permanent bounce or a complaint, and marks the delivery that
// carried the message. Other events are acknowledged and ignored. Replays change nothing.
func (s *Service) ResendWebhook(now func() time.Time) http.Handler {
	if now == nil {
		now = time.Now
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if email.Managed() {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := readBody(w, r)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "unreadable request body", http.StatusBadRequest)
			return
		}
		status := s.receive(r.Context(), r.Header, body, now())
		w.WriteHeader(status)
	})
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	return io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
}

func (s *Service) receive(ctx context.Context, h http.Header, body []byte, now time.Time) int {
	q := sqlc.New(s.deps.DB)
	row, err := q.GetEmailFeedbackSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return http.StatusNotFound // No secret saved: nothing here verifies the sender.
	}
	if err != nil || s.deps.Key == nil {
		return http.StatusServiceUnavailable
	}
	secret, err := s.deps.Key.Open(row.SealedSecret)
	if err != nil {
		return http.StatusServiceUnavailable
	}
	if email.VerifyResendWebhook(string(secret), h, body, now) != nil {
		return http.StatusUnauthorized
	}
	feedback, err := email.ParseResendFeedback(body)
	if err != nil {
		return http.StatusBadRequest
	}
	event := h.Get("svix-id")
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if feedback.Kind != "" {
			addresses := make([]string, 0, len(feedback.To))
			for _, to := range feedback.To {
				if address := domain.SuppressionAddress(to); address != "" {
					addresses = append(addresses, address)
				}
			}
			if len(addresses) > 0 {
				if err := q.UpsertEmailSuppressions(ctx, sqlc.UpsertEmailSuppressionsParams{Addresses: addresses, Reason: feedback.Kind, ProviderEventID: event, Detail: feedback.Detail}); err != nil {
					return err
				}
			}
			if feedback.EmailID != "" {
				if _, err := q.MarkDeliveryFeedback(ctx, sqlc.MarkDeliveryFeedbackParams{Feedback: feedback.Kind, ProviderID: feedback.EmailID}); err != nil {
					return err
				}
			}
		}
		return q.TouchEmailFeedback(ctx)
	})
	if err != nil {
		return http.StatusServiceUnavailable // Resend retries.
	}
	return http.StatusNoContent
}
