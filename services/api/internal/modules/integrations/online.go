package integrations

import (
	"context"
	"slices"
	"strings"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// InteractiveScopes requires both installation consent and a corresponding
// employee permission. Unmapped scopes are owner-only. In particular an
// employee's order write permission alone never includes refunds.
func InteractiveScopes(scopes []string, role string, permissions []string) []string {
	if role == "owner" {
		return slices.Clone(scopes)
	}
	if role != "custom" || !slices.Contains(permissions, "external_apps.use") {
		return nil
	}
	var out []string
	for _, scope := range scopes {
		switch scope {
		case "products.read", "collections.read": // base products.read
		case "markets.read":
			if !slices.Contains(permissions, scope) && !slices.Contains(permissions, "markets.write") && !slices.Contains(permissions, "translations.write") {
				continue
			}
		case "discounts.read":
			if !slices.Contains(permissions, scope) && !slices.Contains(permissions, "discounts.write") {
				continue
			}
		case "support.read", "forms.read", "orders.read", "customers.read":
			if !slices.Contains(permissions, scope) {
				continue
			}
		case "support.reply":
			if !slices.Contains(permissions, "support.read") || !slices.Contains(permissions, scope) {
				continue
			}
		default:
			continue
		}
		out = append(out, scope)
	}
	return out
}

func onlineOperation(scope, op string) bool {
	if strings.HasPrefix(op, "mcp.") || op == "integrationSubscribeSupport" || op == "integrationUnsubscribeSupport" {
		return false
	}
	// Installation-level webhooks and app-owned data require offline authority.
	return scope != "" || op == "integrationIdentity" || op == "integrationShop"
}

// Resolve the original session and member at both preflight and locked admission.
// The offline token's expiry/rotation does not shorten a live online grant.
func admissionToken(ctx context.Context, q *sqlc.Queries, hash []byte, online bool) (sqlc.IntegrationToken, error) {
	if !online {
		return q.FindIntegrationToken(ctx, hash)
	}
	grant, err := q.LiveOnlineGrant(ctx, hash)
	if err != nil {
		return sqlc.IntegrationToken{}, err
	}
	r := grant.IntegrationToken
	r.UserID.Bytes, r.UserID.Valid = grant.UserID, true
	r.ExpiresAt = grant.ExpiresAt.Time
	r.Scopes = InteractiveScopes(r.Scopes, grant.MemberRole, grant.Permissions)
	if len(r.Scopes) == 0 {
		return r, ErrScope
	}
	return r, nil
}
