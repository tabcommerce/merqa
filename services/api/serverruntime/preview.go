package serverruntime

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/config"
)

// MerchantTheme stays in the composed server. The browser gets only an opaque
// handle, never the capability that would turn it into a transferable link.
type MerchantTheme struct {
	Name, Token, Revision string
	Expires               time.Time
	Sandbox               bool
}

func MerchantAccess(a *bootstrap.App) func(context.Context, string, string, bool) (MerchantTheme, error) {
	return func(ctx context.Context, login, theme string, start bool) (MerchantTheme, error) {
		denied := errors.New("preview unavailable")
		id, err := uuid.Parse(theme)
		if err != nil || id.String() != theme {
			return MerchantTheme{}, denied
		}
		services := a.Modules()
		user, err := services.Accounts.Resolve(ctx, login, uuid.Nil)
		if err != nil || user.StoreID == uuid.Nil || user.SupportScope != "" || !user.Can("themes.write") {
			return MerchantTheme{}, denied
		}
		row, err := sqlc.New(a.ServiceContext.DB).GetTheme(ctx, id)
		if err != nil {
			return MerchantTheme{}, denied
		}
		out := MerchantTheme{Name: row.Name}
		if start {
			session, err := services.Editor.CreatePreviewSession(ctx, user.StoreID, id, "link")
			if err != nil {
				return MerchantTheme{}, err
			}
			token, ok := strings.CutPrefix(session.URL, session.Origin+config.PreviewPrefix)
			if !ok {
				return MerchantTheme{}, denied
			}
			out.Token = strings.TrimSuffix(token, "/")
			out.Expires = session.ExpiresAt
			out.Revision = session.RevisionID
			revision, err := uuid.Parse(session.RevisionID)
			if err != nil {
				return MerchantTheme{}, denied
			}
			out.Sandbox, err = services.Themes.NeedsPreviewSandbox(ctx, user.StoreID, revision)
			if err != nil {
				return MerchantTheme{}, err
			}
		}
		return out, nil
	}
}
