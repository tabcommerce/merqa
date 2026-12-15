package forms

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"net/mail"
	"net/url"
	"strings"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

func token() (string, []byte) {
	var raw [32]byte
	rand.Read(raw[:])
	t := hex.EncodeToString(raw[:])
	return t, digest(t)
}
func digest(t string) []byte { d := sha256.Sum256([]byte(t)); return d[:] }
func (s *Service) Subscribe(ctx context.Context, host string, _ storeapi.Shopper, in storeapi.SubscribeInput) (storeapi.FormReceipt, error) {
	var zero storeapi.FormReceipt
	store, err := s.store(ctx, host)
	if err != nil {
		return zero, err
	}
	if s.deps.DB == nil || s.deps.ConfirmationSender == nil {
		return zero, storeapi.Unavailable()
	}
	address := strings.ToLower(strings.TrimSpace(in.Email))
	a, err := mail.ParseAddress(address)
	u, urlErr := url.Parse(in.Origin)
	if !in.Consent || len(address) > 254 || err != nil || a.Address != address || urlErr != nil || u.Host != host || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return zero, &storeapi.Error{Status: 422, Code: "invalid_subscription", Message: "A valid email address and consent are required"}
	}
	confirm, hash := token()
	leave, leaveHash := token()
	var n int64
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNewsletterRequests(ctx); err != nil {
			return err
		}
		if err := q.PrunePendingSubscriptions(ctx); err != nil {
			return err
		}
		var err error
		n, err = q.RequestMarketingConfirmation(ctx, sqlc.RequestMarketingConfirmationParams{Email: address, ConfirmDigest: hash, LeaveDigest: leaveHash})
		return err
	})
	if err != nil {
		return zero, err
	}
	if n != 0 {
		if err := s.deps.ConfirmationSender(ctx, store, address, in.Origin, confirm, leave); err != nil {
			return zero, storeapi.Unavailable()
		}
	}
	return storeapi.FormReceipt{State: "pending"}, nil
}
func (s *Service) Subscription(ctx context.Context, host string, _ storeapi.Shopper, in storeapi.SubscriptionInput) (storeapi.FormReceipt, error) {
	var out storeapi.FormReceipt
	if _, err := s.store(ctx, host); err != nil {
		return out, err
	}
	if s.deps.DB == nil {
		return out, storeapi.Unavailable()
	}
	raw, err := hex.DecodeString(in.Token)
	if err != nil || len(raw) != 32 {
		return out, storeapi.NotFound("Subscription token is invalid")
	}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockStoreCustomers(ctx); err != nil {
			return err
		}
		switch in.Action {
		case "confirm":
			browser, browserHash := token()
			id, err := q.ConfirmMarketingSubscription(ctx, sqlc.ConfirmMarketingSubscriptionParams{Browser: browserHash, Confirmation: digest(in.Token)})
			if errors.Is(err, pgx.ErrNoRows) {
				return storeapi.NotFound("Confirmation expired or already used")
			}
			out = storeapi.FormReceipt{ID: id, State: "subscribed", BrowserToken: browser}
			return err
		case "unsubscribe":
			if err := q.LockNewsletterWithdrawal(ctx); err != nil {
				return err
			}
			out.State = "unsubscribed"
			return q.WithdrawMarketingSubscription(ctx, digest(in.Token))
		default:
			return storeapi.NotFound("Unknown subscription action")
		}
	})
	return out, err
}

// BrowserShopper resolves only a bearer issued after the recipient confirmed the email.
func (s *Service) BrowserShopper(ctx context.Context, _ uuid.UUID, browser string) (storeapi.MarketingShopper, error) {
	if len(browser) != 64 {
		return storeapi.MarketingShopper{}, nil
	}
	id, err := sqlc.New(s.deps.DB).BrowserMarketingSubscription(ctx, digest(browser))
	if errors.Is(err, pgx.ErrNoRows) {
		return storeapi.MarketingShopper{}, nil
	}
	return storeapi.MarketingShopper{Known: err == nil, SubscriptionID: id}, err
}

// AccountShopper accepts an email resolved from a verified customer session by the caller.
func (s *Service) AccountShopper(ctx context.Context, email string) (storeapi.MarketingShopper, error) {
	id, err := sqlc.New(s.deps.DB).ConfirmedSubscriptionByEmail(ctx, strings.ToLower(strings.TrimSpace(email)))
	if errors.Is(err, pgx.ErrNoRows) {
		return storeapi.MarketingShopper{}, nil
	}
	return storeapi.MarketingShopper{Known: err == nil, SubscriptionID: id}, err
}

// MarketingShopper resolves an account cookie through the native account service.
// A guest is identified independently by BrowserShopper after email confirmation.
func (s *Service) MarketingShopper(ctx context.Context, store uuid.UUID, session, _ string) (storeapi.MarketingShopper, error) {
	if session == "" || s.deps.Customer == nil {
		return storeapi.MarketingShopper{}, nil
	}
	customer, err := s.deps.Customer(ctx, store, session)
	if err != nil || customer == nil {
		return storeapi.MarketingShopper{}, err
	}
	return s.AccountShopper(ctx, customer.Email)
}
