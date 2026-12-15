package bootstrap

import (
	"context"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/routes"
	teamroutes "tabcommerce.io/api/internal/http/routes/team"
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/modules/team"
	"tabcommerce.io/api/internal/svc"
)

func init() {
	composition.Configure = append(composition.Configure, func(sc *svc.ServiceContext, o *modules.Options) {
		s := team.New(team.Deps{DB: sc.DB, Now: sc.Now})
		o.ResolveMember = s.Resolve
		o.Invited = s.Invited
		o.DeveloperMember = s.ResolveOn
		o.MemberStores = func(ctx context.Context, user uuid.UUID) ([]stores.Summary, error) {
			return s.Stores(ctx, user, sc.StorefrontOrigin)
		}
	})
	composition.Routes = append(composition.Routes, func(sc *svc.ServiceContext, m *modules.Services) routes.Extension {
		if sc == nil {
			return teamroutes.NewHandler(nil)
		}
		return teamroutes.NewHandler(team.New(team.Deps{DB: sc.DB, Now: sc.Now, SeatLimit: m.SeatLimit}))
	})
}
