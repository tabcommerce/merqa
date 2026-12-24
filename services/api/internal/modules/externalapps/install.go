package externalapps

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
)

func (s *Service) exchange(ctx context.Context, q *sqlc.Queries, r TokenRequest, now pgtype.Timestamptz) (TokenResponse, error) {
	var empty TokenResponse
	c, err := q.LockExternalAppCode(ctx, digest(r.Code))
	if err != nil {
		return empty, err
	}
	challenge := encoding.EncodeToString(digest(r.CodeVerifier))
	if !c.ExpiresAt.After(now.Time) || c.ClientID != r.ClientID || c.RedirectUri != r.RedirectURI || subtle.ConstantTimeCompare([]byte(c.CodeChallenge), []byte(challenge)) != 1 {
		return empty, ErrInvalidGrant
	}
	if c.RedeemedAt.Valid {
		return empty, revoke(ctx, q, c.InstallationID.Bytes, now, "authorization_code_replay")
	}
	if _, err = q.LockExternalAppOwner(ctx, c.ConsentedBy); err != nil {
		return empty, err
	}
	// Consume only the validated consent snapshot. No network I/O under the store lock.
	var m externalapp.Manifest
	if json.Unmarshal(c.Metadata, &m) != nil || m.ClientID != r.ClientID || m.Resource != r.Resource {
		return empty, ErrInvalidGrant
	}
	ns := namespace(m.Merqa.Handle)
	current, err := eligibility(ctx, q, r.ClientID, ns, now.Time)
	if errors.Is(err, ErrLimit) || errors.Is(err, ErrPurging) || errors.Is(err, ErrNamespace) || errors.Is(err, ErrHandle) {
		return empty, ErrInvalidGrant
	}
	if err != nil {
		return empty, err
	}

	var family [16]byte
	rand.Read(family[:])
	p := newPair(family[:], c.Scopes, r.Resource)
	owner := pgtype.UUID{Bytes: c.ConsentedBy, Valid: true}
	in := sqlc.CreateExternalAppParams{
		ClientID: c.ClientID, Name: m.ClientName, Metadata: c.Metadata, ManifestDigest: c.ManifestDigest, Scopes: c.Scopes,
		MetafieldNamespace: pgtype.Text{String: ns, Valid: ns != ""}, InstallerID: owner, Verified: c.Verified, InstalledAt: now.Time,
		FamilyHash: digest(string(family[:])), RefreshHash: digest(p.RefreshToken),
	}
	var a sqlc.ExternalApp
	action := "install"
	before := []string{}
	if current != nil {
		a, err = q.LockExternalAppByClient(ctx, c.ClientID)
		if err != nil {
			return empty, err
		}
	}
	if a.State == "installed" {
		action = "reauthorize"
		before = a.Scopes
		if err = integrations.TrimAppWebhooks(ctx, q, a.TokenID, in.Scopes, in.Metadata, s.sealing, now.Time); err != nil {
			return empty, err
		}
		if err = q.RetireExternalAppGrants(ctx, pgtype.UUID{Bytes: a.ID, Valid: true}); err != nil {
			return empty, err
		}
		if err = s.rebindRelease(ctx, q, a, m.Merqa.Registry, in.ManifestDigest); err != nil {
			return empty, err
		}
		a, err = q.ReauthorizeExternalApp(ctx, sqlc.ReauthorizeExternalAppParams{ID: a.ID, Name: in.Name, Metadata: in.Metadata, ManifestDigest: in.ManifestDigest, Scopes: in.Scopes, InstallerID: owner, Verified: in.Verified, FamilyHash: in.FamilyHash, RefreshHash: in.RefreshHash})
		if err != nil {
			return empty, err
		}
		if err = replaceAccess(ctx, q, a, p, now.Time); err != nil {
			return empty, err
		}
	} else {
		if current != nil {
			// A pending uninstall notice belongs exclusively to the old installation.
			if err = retireOldHooks(ctx, q, a.TokenID, now); err != nil {
				return empty, err
			}
			n, err := q.RemoveRetainedInstallation(ctx, a.ID)
			if err != nil {
				return empty, err
			}
			if n != 1 {
				return empty, ErrInvalidGrant
			}
		}
		in.TokenID = uuid.New()
		if err = q.CreateExternalAppToken(ctx, sqlc.CreateExternalAppTokenParams{ID: in.TokenID, Name: in.Name, TokenHash: digest(p.AccessToken), Scopes: in.Scopes, CreatedAt: now.Time, ExpiresAt: now.Time.Add(time.Hour)}); err != nil {
			return empty, err
		}
		previous := a.ID
		a, err = q.CreateExternalApp(ctx, in)
		if err == nil && current != nil {
			err = q.ReattachAppFields(ctx, sqlc.ReattachAppFieldsParams{Previous: previous, Replacement: a.ID})
		}
		if err != nil {
			return empty, err
		}
	}
	p.InstallationID = a.ID
	n, err := q.RedeemExternalAppCode(ctx, sqlc.RedeemExternalAppCodeParams{CodeHash: c.CodeHash, Stamp: now, Installation: a.ID})
	if err != nil {
		return empty, err
	}
	if n != 1 {
		return empty, ErrInvalidGrant
	}
	return p, record(ctx, q, a, before, a.Scopes, owner, action, "")
}
