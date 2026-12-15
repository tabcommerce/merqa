package bootstrap

import (
	"tabcommerce.io/api/internal/http/routes"
	"tabcommerce.io/api/internal/http/routes/themecontent"
	translationroutes "tabcommerce.io/api/internal/http/routes/translations"
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/modules/translations"
	"tabcommerce.io/api/internal/svc"
)

func init() {
	composition.Routes = append(composition.Routes,
		func(sc *svc.ServiceContext, m *modules.Services) routes.Extension {
			if sc == nil {
				return translationroutes.NewHandler(nil)
			}
			return translationroutes.NewHandler(translations.New(translations.Deps{
				DB: sc.DB, Audit: m.Audit, Themes: m.Themes,
			}))
		},
		func(sc *svc.ServiceContext, m *modules.Services) routes.Extension {
			if sc == nil {
				return themecontent.NewHandler(nil)
			}
			return themecontent.NewHandler(m.Themes)
		},
	)
}
