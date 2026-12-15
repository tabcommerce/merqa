package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/sealedbox"
)

// Re-read the current grant under the store lock on every command. A prior
// admission must never restore a destination or topic after reauthorization.
func appGrant(ctx context.Context, q *sqlc.Queries, a Admission) (sqlc.ExternalApp, error) {
	if a.InstallationID == nil || a.ClientID == nil {
		return sqlc.ExternalApp{}, ErrForbidden
	}
	app, err := q.ExternalAppByClient(ctx, *a.ClientID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (app.ID != *a.InstallationID || app.TokenID != a.ID || app.State != "installed" || app.CredentialState != "active") {
		return sqlc.ExternalApp{}, ErrUnauthorized
	}
	return app, err
}

func registeredCallback(snapshot []byte, raw string) bool {
	var m externalapp.Manifest
	development := os.Getenv("APP_ENV") == "development"
	return json.Unmarshal(snapshot, &m) == nil && m.AcceptsWebhook(raw, development) &&
		(validCallback(raw) || externalapp.DevelopmentWebhook(m.ClientID, raw, development))
}

func (s *Service) AppWebhooks(ctx context.Context, a Admission) ([]Webhook, error) {
	q := sqlc.New(s.deps.DB)
	if _, err := appGrant(ctx, q, a); err != nil {
		return nil, err
	}
	rows, err := q.ListIntegrationWebhooks(ctx, pgtype.UUID{Bytes: a.ID, Valid: true})
	return integrationWebhooks(rows, a.ID), err
}

func appHook(ctx context.Context, q *sqlc.Queries, a Admission, id uuid.UUID) (sqlc.ApplicationInstallation, error) {
	if _, err := appGrant(ctx, q, a); err != nil {
		return sqlc.ApplicationInstallation{}, err
	}
	return webhookRow(ctx, q, a.StoreID, a.ID, id)
}

func (s *Service) AppWebhook(ctx context.Context, a Admission, id uuid.UUID) (Webhook, error) {
	r, err := appHook(ctx, sqlc.New(s.deps.DB), a, id)
	return webhook(r), err
}

func (s *Service) AppCommandWebhook(ctx context.Context, a Admission, id uuid.UUID, in WebhookCommand) (Webhook, error) {
	return s.commandWebhook(ctx, uuid.Nil, a.StoreID, a.ID, id, in, &a)
}

func (s *Service) AppSetWebhookState(ctx context.Context, a Admission, id uuid.UUID, revision int64, state string) (Webhook, error) {
	r, err := s.AppWebhook(ctx, a, id)
	if err != nil {
		return Webhook{}, err
	}
	return s.AppCommandWebhook(ctx, a, id, WebhookCommand{ExpectedRevision: revision, Name: r.Name, State: state, Topics: r.Topics})
}

func (s *Service) AppDeliveries(ctx context.Context, a Admission, id uuid.UUID, cursor string) (Deliveries, error) {
	if len(cursor) > 256 {
		return Deliveries{}, ErrInvalid
	}
	hook, err := appHook(ctx, sqlc.New(s.deps.DB), a, id)
	if err != nil {
		return Deliveries{}, err
	}
	return s.deliveryPage(ctx, hook, cursor)
}

func (s *Service) AppRetryDelivery(ctx context.Context, a Admission, id, key uuid.UUID) (Deliveries, error) {
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockIntegrationStore(ctx); err != nil {
			return err
		}
		hook, err := appHook(ctx, q, a, id)
		if err != nil {
			return err
		}
		if webhook(hook).Status != "active" {
			return ErrWebhookConflict
		}
		return retryDelivery(ctx, q, a.StoreID, pgtype.UUID{Bytes: id, Valid: true}, hook, key, s.deps.Now().UTC())
	})
	if err != nil {
		return Deliveries{}, err
	}
	s.recordAppWebhook(ctx, a, id, "retry")
	return s.AppDeliveries(ctx, a, id, "")
}

func (s *Service) recordAppWebhook(ctx context.Context, a Admission, id uuid.UUID, action string) {
	if s.deps.Audit != nil {
		s.deps.Audit.Record(ctx, audit.Actor{StoreID: a.StoreID, IntegrationID: a.ID}, audit.Write{Action: "webhook." + action, ResourceType: "webhook", ResourceID: id.String()}, nil)
	}
}

// TrimAppWebhooks runs inside the grant transaction. A nil snapshot denotes a
// scope-only reduction. Reauthorization also checks sealed destinations.
func TrimAppWebhooks(ctx context.Context, q *sqlc.Queries, token uuid.UUID, scopes []string, snapshot []byte, key *sealedbox.PrivateKey, now time.Time) error {
	rows, err := q.ListIntegrationWebhooks(ctx, pgtype.UUID{Bytes: token, Valid: true})
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.DesiredState == "removed" {
			continue
		}
		kept := make([]string, 0, len(r.Topics))
		for _, topic := range r.Topics {
			if scope, ok := topicScope(topic); ok && slices.Contains(scopes, scope) {
				kept = append(kept, topic)
			}
		}
		if snapshot != nil && r.Config != nil {
			if key == nil {
				return ErrInvalid
			}
			raw, e := key.Open(r.Config)
			var d destination
			if e != nil || json.Unmarshal(raw, &d) != nil || d.Webhook != r.ID || !registeredCallback(snapshot, d.URL) {
				kept = nil
			}
		}
		if len(kept) == len(r.Topics) {
			continue
		}
		in := WebhookCommand{ExpectedRevision: r.Revision, Name: r.Name, State: r.DesiredState, Topics: kept}
		if len(kept) == 0 {
			in.State = "removed"
			in.Topics = r.Topics
			r.Config = nil
		}
		if _, err = changeWebhook(ctx, q, r.ID, in, r.Config, now); err != nil {
			return err
		}
	}
	return nil
}
