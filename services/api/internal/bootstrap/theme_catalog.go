package bootstrap

import (
	"tabcommerce.io/api/internal/http/routes"
	catalogroutes "tabcommerce.io/api/internal/http/routes/themecatalog"
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/svc"
)

func init() {
	composition.Routes = append(composition.Routes, func(sc *svc.ServiceContext, m *modules.Services) routes.Extension {
		h := &catalogroutes.Handler{}
		if sc != nil {
			h.Service = m.Themes
		}
		return h
	})
}
