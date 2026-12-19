package stores

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/email"
)

var (
	ErrPasswordChanged      = errors.New("the password settings changed; reload and try again")
	ErrPasswordSubscription = errors.New("Opening your store needs an active subscription. Choose a plan in Billing")
	ErrInvalidPassword      = errors.New("enter a password of 1 to 100 characters and a message of at most 500")
)

// Password is the storefront password (storefront-password.md). It is shared with visitors, so
// Admin shows it. Version identifies the access token without revealing it.
type Password struct {
	Enabled    bool
	Password   string
	Message    string
	Version    string
	OrderEmail *LaunchCheck
	CanDisable *bool
}

type PasswordInput struct {
	AcknowledgedOrderEmailReason string
	Enabled                      bool
	Password                     string
	Message                      string
	Version                      string
}

func (s *Service) Password(ctx context.Context, id uuid.UUID) (Password, error) {
	row, err := sqlc.New(s.deps.DB).GetStorePassword(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return Password{}, ErrNotFound
	}
	if err != nil {
		return Password{}, err
	}
	allowed := s.canDisablePassword(ctx, id)
	check := OrderEmailCheck(ctx, sqlc.New(s.deps.DB), s.deps.AdminKey, id)
	return Password{OrderEmail: &check, Enabled: row.PasswordEnabled, Password: row.Password, Message: row.PasswordMessage, Version: row.Version, CanDisable: &allowed}, nil
}

func (s *Service) canDisablePassword(ctx context.Context, id uuid.UUID) bool {
	ok, err := sqlc.New(s.deps.DB).StoreMayOpen(ctx)
	if err != nil || !ok {
		return false
	}
	if s.deps.PasswordSubscription == nil {
		return !s.deps.IncludeServicePauses
	}
	allowed, err := s.deps.PasswordSubscription(ctx, id)
	return err == nil && allowed
}

// SavePassword writes the settings against the version the merchant saw. Changing the switch or
// the password replaces the access token, so every earlier admission ends; turning the password on
// purges the store's cached pages, which were cached while anyone could see them.
func (s *Service) SavePassword(ctx context.Context, actor audit.Actor, in PasswordInput) (Password, error) {
	in.Password, in.Message = strings.TrimSpace(in.Password), strings.TrimSpace(in.Message)
	if in.Password == "" || utf8.RuneCountInString(in.Password) > 100 || utf8.RuneCountInString(in.Message) > 500 {
		return Password{}, ErrInvalidPassword
	}
	var observed pgtype.Timestamptz
	if !in.Enabled && s.deps.IncludeServicePauses {
		var err error
		observed, err = sqlc.New(s.deps.DB).StorePasswordBillingObservation(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return Password{}, ErrNotFound
		}
		if err != nil {
			return Password{}, err
		}
		if !s.canDisablePassword(ctx, actor.StoreID) {
			return Password{}, ErrPasswordSubscription
		}
	}
	opening := !in.Enabled
	var managedCheck LaunchCheck
	if opening && email.Managed() {
		managedCheck = OrderEmailCheck(ctx, sqlc.New(s.deps.DB), s.deps.AdminKey, actor.StoreID)
	}
	var out Password
	err := s.inTx(ctx, func(q *sqlc.Queries) error {
		current, err := q.LockStorePassword(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if current.Version != in.Version {
			return ErrPasswordChanged
		}
		if opening {
			ok, err := q.StoreMayOpen(ctx)
			if err != nil {
				return err
			}
			if !ok {
				return ErrPasswordSubscription
			}
		}
		if observed.Valid {
			latest, err := q.StorePasswordBillingObservation(ctx)
			if err != nil {
				return err
			}
			if !latest.Time.Equal(observed.Time) {
				return ErrPasswordSubscription
			}
		}
		if current.PasswordEnabled && !in.Enabled {
			check := managedCheck
			if !email.Managed() {
				check = OrderEmailCheck(ctx, q, s.deps.AdminKey, actor.StoreID)
			}
			if check.Status == "warning" && check.Reason != in.AcknowledgedOrderEmailReason {
				return ErrOrderEmailAcknowledgement
			}
		}
		rotate := current.PasswordEnabled != in.Enabled || current.Password != in.Password
		token := make([]byte, 32)
		if _, err := rand.Read(token); err != nil {
			return err
		}
		row, err := q.SaveStorePassword(ctx, sqlc.SaveStorePasswordParams{Enabled: in.Enabled, Password: in.Password, Message: in.Message, Rotate: rotate, Token: token})
		if err != nil {
			return err
		}
		if (in.Enabled && !current.PasswordEnabled) || rotate {
			if err := q.BumpEdgeCacheGeneration(ctx); err != nil {
				return err
			}
		}
		out = Password{Enabled: row.PasswordEnabled, Password: row.Password, Message: row.PasswordMessage, Version: row.Version}
		// The password itself is not recorded: the audit says what changed.
		changes, _ := json.Marshal(map[string]any{"before": map[string]bool{"enabled": current.PasswordEnabled}, "after": map[string]any{"enabled": in.Enabled, "password_changed": current.Password != in.Password}})
		return q.InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{UserID: pgtype.UUID{Bytes: actor.UserID, Valid: actor.UserID != uuid.Nil}, Action: "store.password_updated", ResourceType: "store", ResourceID: actor.StoreID.String(), Changes: changes, Outcome: "succeeded"})
	})
	return out, err
}
