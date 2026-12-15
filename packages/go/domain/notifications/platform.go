package notifications

import (
	"context"
	"errors"
	"strings"
)

// Platform templates are the `account_` defaults: mail Merqa sends its own
// users (account codes, owner billing email, the ops test). Merchants can't
// list or edit them; they share the layout of every other default.

var ErrNotPlatform = errors.New("notifications: not a platform template")

// IsPlatform reports a platform template key.
func IsPlatform(key string) bool { return strings.HasPrefix(key, "account_") }

// RenderPlatform renders a platform template with Merqa as the brand.
func RenderPlatform(ctx context.Context, key string, vars map[string]any) (Rendered, error) {
	t, ok := Default(key)
	if !ok || !IsPlatform(key) {
		return Rendered{}, ErrNotPlatform
	}
	all := map[string]any{"shop": map[string]any{"name": "Merqa"}}
	for k, v := range vars {
		all[k] = v
	}
	return Render(ctx, t, all)
}

// PlatformSample is every variable the platform templates use.
func PlatformSample() map[string]any {
	return map[string]any{
		"shop": map[string]any{"name": "Merqa"}, "code": "123456",
		"store_name": "Field Notes", "owner_name": "Ada", "plan": "Launch", "orders": "412", "limit": "300", "percent": 100,
		"month": "November 2026", "billing_url": "https://admin.merqa.app/store/00000000-0000-4000-8000-000000000000/settings/billing",
		"from": "Merqa <noreply@merqa.app>", "source": "console",
	}
}
