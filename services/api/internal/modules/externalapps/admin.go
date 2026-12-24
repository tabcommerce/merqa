package externalapps

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
)

var (
	ErrScopes      = errors.New("scopes must be a non-empty subset of the current grant")
	ErrUninstalled = errors.New("app is uninstalled")
)

type ExternalApp struct {
	Embed    *externalapp.Embed    `json:"embed,omitempty"`
	Registry *externalapp.Registry `json:"registry,omitempty"`
	AppIdentity
	ID                       uuid.UUID      `json:"id" format:"uuid"`
	State                    string         `json:"state" enum:"installed,uninstalled"`
	Credentials              string         `json:"credentials" enum:"active,reauthorization_required"`
	CredentialsRevokedReason *string        `json:"credentials_revoked_reason" nullable:"true" enum:"refresh_token_reuse,authorization_code_replay"`
	CredentialsRevokedAt     *time.Time     `json:"credentials_revoked_at" nullable:"true"`
	Scopes                   []string       `json:"scopes"`
	Namespace                *string        `json:"namespace" nullable:"true"`
	OpenURL                  *string        `json:"open_url" nullable:"true"`
	InstalledAt              time.Time      `json:"installed_at"`
	InstalledBy              *string        `json:"installed_by" nullable:"true"`
	LastUsedAt               *time.Time     `json:"last_used_at" nullable:"true"`
	Webhooks                 WebhookSummary `json:"webhooks"`
	UninstalledAt            *time.Time     `json:"uninstalled_at" nullable:"true"`
	PurgeAt                  *time.Time     `json:"purge_at" nullable:"true"`
	PurgeDelayed             bool           `json:"purge_delayed"`
	Revision                 int64          `json:"revision"`
}
type WebhookSummary struct {
	Total   int `json:"total"`
	Paused  int `json:"paused"`
	Failing int `json:"failing"`
}
type ExternalAppDetail struct {
	ExternalApp
	Subscriptions []AppSubscription `json:"subscriptions"`
	Requests      RequestVolume     `json:"requests"`
}
type AppSubscription struct {
	ID             uuid.UUID  `json:"id" format:"uuid"`
	Name           string     `json:"name"`
	Topics         []string   `json:"topics"`
	Status         string     `json:"status" enum:"setup_required,active,paused"`
	Failing        bool       `json:"failing"`
	LastDeliveryAt *time.Time `json:"last_delivery_at" nullable:"true"`
}
type RequestVolume struct {
	Last24h   int64 `json:"last_24h"`
	Last7d    int64 `json:"last_7d"`
	Truncated bool  `json:"truncated"`
}

func timestamp(v pgtype.Timestamptz) *time.Time {
	if !v.Valid {
		return nil
	}
	return &v.Time
}

func publishedScopes(scopes []string) []string {
	out := make([]string, 0, len(scopes))
	for _, scope := range integrations.OwnerScopes {
		if slices.Contains(scopes, scope) {
			out = append(out, scope)
		}
	}
	return out
}

func (s *Service) summary(r sqlc.AdminExternalAppsRow, store uuid.UUID) ExternalApp {
	app := ExternalApp{
		AppIdentity: s.appIdentity(r.ClientID, r.Name),
		ID:          r.ID, State: r.State, Credentials: r.CredentialState, Scopes: publishedScopes(r.Scopes),
		InstalledAt: r.InstalledAt, LastUsedAt: timestamp(r.LastUsedAt), UninstalledAt: timestamp(r.UninstalledAt),
		PurgeAt: timestamp(r.PurgeAt), PurgeDelayed: r.PurgeDelayed, Revision: r.Revision,
	}
	if r.Installer != "" {
		app.InstalledBy = &r.Installer
	}
	if r.MetafieldNamespace.Valid {
		app.Namespace = &r.MetafieldNamespace.String
	}
	if app.Credentials == "reauthorization_required" {
		app.CredentialsRevokedAt = timestamp(r.RevokedAt)
		switch r.RevocationReason {
		case "authorization_code_replay", "refresh_token_reuse":
			app.CredentialsRevokedReason = &r.RevocationReason
		}
	}
	// The installed snapshot is the only authority for Open. An unavailable
	// origin or unreadable snapshot must not prevent the owner from uninstalling.
	var m externalapp.Manifest
	if app.State == "installed" && s.issuer != "" && json.Unmarshal(r.Metadata, &m) == nil {
		app.OpenURL = OpenURL(m.Merqa.AppURL, s.issuer, store)
		if caps, err := externalapp.Capabilities(r.ClientID, r.Metadata, s.fetch.development); err == nil {
			app.Embed, app.Registry = caps.Embed, caps.Registry
		}
	}
	return app
}

func (w *WebhookSummary) add(r sqlc.AdminExternalAppsRow) AppSubscription {
	status := r.DesiredState.String
	if !r.Configured {
		status = "setup_required"
	}
	sub := AppSubscription{ID: r.WebhookID.Bytes, Name: r.WebhookName.String, Topics: r.Topics, Status: status,
		Failing: status == "active" && r.DeliveryState == "failed", LastDeliveryAt: timestamp(r.LastDeliveryAt)}
	w.Total++
	if status == "paused" {
		w.Paused++
	}
	if sub.Failing {
		w.Failing++
	}
	return sub
}

// InstalledForSupport reads only local installation summaries. It never
// refreshes the directory, runs a purge or returns installer or launch data.
func (s *Service) InstalledForSupport(ctx context.Context) ([]ExternalApp, error) {
	rows, err := sqlc.New(s.db).AdminExternalApps(ctx, sqlc.AdminExternalAppsParams{})
	if err != nil {
		return nil, err
	}
	apps := []ExternalApp{}
	for _, r := range rows {
		if r.State != "installed" || len(apps) > 0 && apps[len(apps)-1].ID == r.ID {
			continue
		}
		apps = append(apps, ExternalApp{AppIdentity: AppIdentity{Name: r.Name, ClientID: r.ClientID}, ID: r.ID, State: r.State, Credentials: r.CredentialState, InstalledAt: r.InstalledAt, Scopes: publishedScopes(r.Scopes)})
	}
	return apps, nil
}

func (s *Service) List(ctx context.Context, user, store uuid.UUID) ([]ExternalApp, error) {
	q := sqlc.New(s.db)
	if err := requireOwner(ctx, q, user); err != nil {
		return nil, err
	}
	s.refreshDirectory(ctx)
	apps, err := s.listLocal(ctx, q, store)
	if err == nil {
		s.PurgeDue(ctx)
	}
	return apps, err
}

func (s *Service) listLocal(ctx context.Context, q *sqlc.Queries, store uuid.UUID) ([]ExternalApp, error) {
	rows, err := q.AdminExternalApps(ctx, sqlc.AdminExternalAppsParams{})
	if err != nil {
		return nil, err
	}
	apps := []ExternalApp{}
	for _, r := range rows {
		if len(apps) == 0 || apps[len(apps)-1].ID != r.ID {
			apps = append(apps, s.summary(r, store))
		}
		if r.WebhookID.Valid {
			apps[len(apps)-1].Webhooks.add(r)
		}
	}
	return apps, nil
}

func (s *Service) Detail(ctx context.Context, user, store, id uuid.UUID) (ExternalAppDetail, error) {
	q := sqlc.New(s.db)
	if err := requireOwner(ctx, q, user); err != nil {
		return ExternalAppDetail{}, err
	}
	// Keep the refresh out of detail, which also runs inside Reduce’s transaction.
	s.refreshDirectory(ctx)
	return s.detail(ctx, q, store, id)
}
func (s *Service) detail(ctx context.Context, q *sqlc.Queries, store, id uuid.UUID) (ExternalAppDetail, error) {
	var out ExternalAppDetail
	rows, err := q.AdminExternalApps(ctx, sqlc.AdminExternalAppsParams{Installation: pgtype.UUID{Bytes: id, Valid: true}})
	if err != nil {
		return out, err
	}
	if len(rows) == 0 {
		return out, ErrNotFound
	}
	volume, err := q.AppRequestVolume(ctx, rows[0].TokenID)
	if err != nil {
		return out, err
	}
	out.ExternalApp = s.summary(rows[0], store)
	out.Requests = RequestVolume{volume.LastDay, volume.LastWeek, volume.Truncated}
	out.Subscriptions = []AppSubscription{}
	for _, r := range rows {
		if r.WebhookID.Valid {
			out.Subscriptions = append(out.Subscriptions, out.Webhooks.add(r))
		}
	}
	return out, nil
}

func lockManagedApp(ctx context.Context, q *sqlc.Queries, user, id uuid.UUID) (sqlc.ExternalApp, error) {
	if _, err := q.LockIntegrationStore(ctx); err != nil {
		return sqlc.ExternalApp{}, err
	}
	if _, err := q.LockExternalAppOwner(ctx, user); errors.Is(err, pgx.ErrNoRows) {
		return sqlc.ExternalApp{}, ErrOwner
	} else if err != nil {
		return sqlc.ExternalApp{}, err
	}
	a, err := q.LockExternalAppByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

func (s *Service) Reduce(ctx context.Context, user, store, id uuid.UUID, expected int64, scopes []string) (ExternalAppDetail, error) {
	var out ExternalAppDetail
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		a, err := lockManagedApp(ctx, q, user, id)
		if err != nil {
			return err
		}
		now, err := q.ExternalAppClock(ctx)
		if err != nil {
			return err
		}
		if a.State != "installed" {
			if age := now.Time.Sub(a.PurgeAt.Time); age >= 0 && age <= 24*time.Hour {
				return ErrNotFound
			}
			return ErrUninstalled
		}
		if expected != a.Revision {
			return ErrConflict
		}
		if len(scopes) == 0 || len(scopes) > len(a.Scopes) {
			return ErrScopes
		}
		kept := publishedScopes(scopes)
		if len(kept) != len(scopes) {
			return ErrScopes
		}
		for _, scope := range kept {
			if !slices.Contains(a.Scopes, scope) {
				return ErrScopes
			}
		}
		if err = q.DeleteUnredeemedAppCodes(ctx, a.ClientID); err != nil {
			return err
		}
		if err = q.ReduceExternalAppScopes(ctx, sqlc.ReduceExternalAppScopesParams{ID: id, Scopes: kept}); err != nil {
			return err
		}
		if err = integrations.TrimAppWebhooks(ctx, q, a.TokenID, kept, nil, nil, now.Time); err != nil {
			return err
		}
		if err = record(ctx, q, a, a.Scopes, kept, pgtype.UUID{Bytes: user, Valid: true}, "reduce_scopes", ""); err != nil {
			return err
		}
		out, err = s.detail(ctx, q, store, id)
		return err
	})
	return out, err
}
func requireOwner(ctx context.Context, q *sqlc.Queries, user uuid.UUID) error {
	row, err := q.IntegrationOwner(ctx, user)
	if err != nil {
		return err
	}
	if !row.Owner || row.Exiting {
		return ErrOwner
	}
	return nil
}
