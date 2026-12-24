package externalapps

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
)

var (
	ErrNotFound  = errors.New("installation not found")
	ErrConflict  = errors.New("installation changed")
	ErrRetention = errors.New("invalid data retention choice")
)

func (s *Service) Uninstall(ctx context.Context, user, id uuid.UUID, expected int64, data string) (ExternalApp, error) {
	var result ExternalApp
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		a, err := lockManagedApp(ctx, q, user, id)
		if err != nil {
			return err
		}
		if a.State == "installed" {
			if expected != a.Revision {
				return ErrConflict
			}
			if data != "" && data != "retain" && data != "delete" {
				return ErrRetention
			}
			now, err := q.ExternalAppClock(ctx)
			if err != nil {
				return err
			}
			if _, err = uninstall(ctx, q, a, pgtype.UUID{Bytes: user, Valid: true}, data == "delete", now); err != nil {
				return err
			}
		}
		// Even immediate purge has an idempotent response until the row is gone.
		rows, err := q.AdminExternalApps(ctx, sqlc.AdminExternalAppsParams{Installation: pgtype.UUID{Bytes: id, Valid: true}, IncludePurging: true})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return ErrNotFound
		}
		result = s.summary(rows[0], uuid.Nil)
		return nil
	})
	if err == nil && data == "delete" {
		s.PurgeDue(ctx)
	}
	return result, err
}

func (s *Service) ValidRevocation(client, token string) bool {
	if _, err := externalapp.ParseClientID(client, s.fetch.development); err != nil {
		return false
	}
	if (strings.HasPrefix(token, "mq_at_") || strings.HasPrefix(token, "mq_mc_") || strings.HasPrefix(token, "mq_on_")) && len(token) == 49 {
		b, err := encoding.DecodeString(token[6:])
		return err == nil && len(b) == 32
	}
	return s.ValidTokenRequest(TokenRequest{GrantType: "refresh_token", ClientID: client, RefreshToken: token})
}

// Revoke never treats a known family identifier or an older token as proof
// of ownership. Only a current credential can uninstall, always with retention.
func (s *Service) Revoke(ctx context.Context, client, token string) error {
	if !s.ValidRevocation(client, token) {
		return nil
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockIntegrationStore(ctx); err != nil {
			return err
		}
		if strings.HasPrefix(token, "mq_on_") {
			return q.RevokeOnlineGrant(ctx, sqlc.RevokeOnlineGrantParams{TokenHash: digest(token), ClientID: client})
		}
		a, err := q.LockExternalAppByClient(ctx, client)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if a.State != "installed" || a.CredentialState != "active" {
			return nil
		}
		now, err := q.ExternalAppClock(ctx)
		if err != nil {
			return err
		}
		if strings.HasPrefix(token, "mq_at_") || strings.HasPrefix(token, "mq_mc_") {
			r, err := q.FindIntegrationToken(ctx, digest(token))
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if r.Kind != "app" || r.ID != a.TokenID || r.RevokedAt.Valid || !r.ExpiresAt.After(now.Time) {
				return nil
			}
		} else if subtle.ConstantTimeCompare(digest(token), a.RefreshHash) != 1 {
			return nil
		}
		_, err = uninstall(ctx, q, a, pgtype.UUID{}, false, now)
		return err
	})
}

// purge_at is the visibility boundary and the indexed input to C1's batch
// cleanup. Neither physical purge nor delivery is performed inside this lock.
func uninstall(ctx context.Context, q *sqlc.Queries, a sqlc.ExternalApp, user pgtype.UUID, deleteData bool, now pgtype.Timestamptz) (sqlc.ExternalApp, error) {
	due := now
	if !deleteData {
		due.Time = now.Time.Add(30 * 24 * time.Hour)
	}
	if err := q.RevokeUninstalledAccess(ctx, sqlc.RevokeUninstalledAccessParams{ID: a.TokenID, RevokedAt: now}); err != nil {
		return a, err
	}
	if err := q.DeleteUnredeemedAppCodes(ctx, a.ClientID); err != nil {
		return a, err
	}
	updated, err := q.UninstallExternalApp(ctx, sqlc.UninstallExternalAppParams{ID: a.ID, UninstalledAt: now, PurgeAt: due})
	if err != nil {
		return a, err
	}
	token := pgtype.UUID{Bytes: a.TokenID, Valid: true}
	hook, err := q.UninstallWebhooks(ctx, sqlc.UninstallWebhooksParams{Token: token, Stamp: now})
	hasNotice := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return a, err
	}
	if err = q.CancelUninstalledDeliveries(ctx, sqlc.CancelUninstalledDeliveriesParams{Token: token, Stamp: now.Time}); err != nil {
		return a, err
	}
	if hasNotice {
		store, err := q.InstanceID(ctx)
		if err != nil {
			return a, err
		}
		event := uuid.New()
		body, err := json.Marshal(map[string]any{"id": event, "version": 1, "type": "app.uninstalled", "store_id": store, "time": now.Time.UTC().Format(time.RFC3339), "resource": map[string]int{"id": 0}})
		if err != nil {
			return a, err
		}
		if err = q.QueueUninstallNotice(ctx, sqlc.QueueUninstallNoticeParams{Event: event, Hook: hook.ID, Revision: hook.Revision, Body: string(body), Stamp: now.Time, Deadline: pgtype.Timestamptz{Time: now.Time.Add(24 * time.Hour), Valid: true}}); err != nil {
			return a, err
		}
	}
	return updated, record(ctx, q, a, a.Scopes, []string{}, user, "uninstall", "")
}

func retireOldHooks(ctx context.Context, q *sqlc.Queries, id uuid.UUID, now pgtype.Timestamptz) error {
	token := pgtype.UUID{Bytes: id, Valid: true}
	// A terminal attempt updates the delivery first and then clears its
	// webhook. Take the same locks in the same order during reinstallation.
	if err := q.CancelUninstalledDeliveries(ctx, sqlc.CancelUninstalledDeliveriesParams{Token: token, Stamp: now.Time}); err != nil {
		return err
	}
	return q.RemoveIntegrationWebhooks(ctx, sqlc.RemoveIntegrationWebhooksParams{TokenID: token, Now: now.Time})
}
