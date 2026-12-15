package integrations

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"regexp"
	"strings"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	provider "tabcommerce.io/platform/klaviyo"
	"time"
)

type KlaviyoInput struct {
	APIKey  string  `json:"api_key,omitempty" maxLength:"256"`
	Enabled bool    `json:"enabled"`
	ListID  *string `json:"list_id" maxLength:"128"`
}
type KlaviyoSettings struct {
	Connected   bool             `json:"connected"`
	Enabled     bool             `json:"enabled"`
	AccountName *string          `json:"account_name"`
	ListID      *string          `json:"list_id"`
	VerifiedAt  *time.Time       `json:"verified_at"`
	Counts      map[string]int64 `json:"counts"`
}
type KlaviyoDelivery struct {
	EventID       string     `json:"event_id"`
	Kind          string     `json:"kind"`
	Status        string     `json:"status" enum:"pending,retrying,delivered,dead"`
	Attempts      int32      `json:"attempts"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	NextAttemptAt *time.Time `json:"next_attempt_at"`
	LastError     *string    `json:"last_error"`
}
type KlaviyoPage struct {
	Items      []KlaviyoDelivery `json:"items"`
	NextCursor *string           `json:"next_cursor"`
}

var privateKeyFormat = regexp.MustCompile("^pk_[A-Za-z0-9]{1,253}$")

func (s *Service) klaviyoSettings(ctx context.Context, user, store uuid.UUID) (KlaviyoSettings, error) {
	q := sqlc.New(s.deps.DB)
	settings := KlaviyoSettings{Counts: map[string]int64{"dead": 0, "pending": 0, "retrying": 0, "delivered": 0}}
	if err := owner(ctx, q, user, store, true); err != nil {
		return settings, err
	}
	row, err := q.ReadKlaviyoSettings(ctx)
	if err == nil {
		settings.Connected = true
		settings.Enabled = row.Enabled
		settings.VerifiedAt = &row.VerifiedAt
		if row.AccountName != "" {
			settings.AccountName = &row.AccountName
		}
		if row.List != "" {
			settings.ListID = &row.List
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return settings, err
	}
	counts, err := q.KlaviyoCounts(ctx)
	for _, c := range counts {
		settings.Counts[c.Status] = c.Total
	}
	return settings, err
}
func (s *Service) saveKlaviyo(ctx context.Context, user, store uuid.UUID, in KlaviyoInput, client provider.Client) (KlaviyoSettings, error) {
	var zero KlaviyoSettings
	q := sqlc.New(s.deps.DB)
	if err := owner(ctx, q, user, store, false); err != nil {
		return zero, err
	}
	prior, err := q.ReadKlaviyoSettings(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return zero, err
	}
	key := in.APIKey
	if key == "" && len(prior.SealedApiKey) > 0 {
		raw, err := s.deps.Sealing.Open(prior.SealedApiKey)
		if err != nil {
			return zero, err
		}
		key = string(raw)
		clear(raw)
	}
	if !privateKeyFormat.MatchString(key) {
		return zero, ErrInvalid
	}
	list := ""
	if in.ListID != nil {
		list = *in.ListID
	}
	name, err := client.Verify(ctx, key, list)
	if err != nil {
		return zero, err
	}
	sealed, err := s.deps.Sealing.Public().Seal([]byte(key))
	if err != nil {
		return zero, err
	}
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockKlaviyoSettings(ctx); err != nil {
			return err
		}
		if err := owner(ctx, q, user, store, false); err != nil {
			return err
		}
		current, err := q.ReadKlaviyoSettings(ctx)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !bytes.Equal(current.SealedApiKey, prior.SealedApiKey) {
			return ErrConflict
		}
		return q.SaveKlaviyoSettings(ctx, sqlc.SaveKlaviyoSettingsParams{SealedApiKey: sealed, SealingKeyID: hex.EncodeToString(s.deps.Sealing.Public().KeyID()), Enabled: in.Enabled, List: list, AccountName: name})
	})
	if err != nil {
		return zero, err
	}
	return s.klaviyoSettings(ctx, user, store)
}
func (s *Service) klaviyoActivity(ctx context.Context, user, store uuid.UUID, status, cursor string) (KlaviyoPage, error) {
	page := KlaviyoPage{Items: []KlaviyoDelivery{}}
	q := sqlc.New(s.deps.DB)
	if err := owner(ctx, q, user, store, true); err != nil {
		return page, err
	}
	statuses := []string{}
	if status != "" {
		statuses = strings.Split(status, ",")
		for _, v := range statuses {
			switch v {
			case "pending", "retrying", "delivered", "dead":
			default:
				return page, ErrInvalid
			}
		}
	}
	rows, err := q.KlaviyoActivity(ctx, sqlc.KlaviyoActivityParams{Statuses: statuses, CursorID: cursor})
	if err != nil {
		return page, err
	}
	if len(rows) > 50 {
		page.NextCursor = &rows[49].EventID
		rows = rows[:50]
	}
	for _, r := range rows {
		d := KlaviyoDelivery{EventID: r.EventID, Kind: r.Kind, Status: r.Status, Attempts: r.Attempts, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
		if r.LastError.Valid {
			d.LastError = &r.LastError.String
		}
		if r.Status == "pending" || r.Status == "retrying" {
			d.NextAttemptAt = &r.NextAttemptAt
		}
		page.Items = append(page.Items, d)
	}
	return page, nil
}
