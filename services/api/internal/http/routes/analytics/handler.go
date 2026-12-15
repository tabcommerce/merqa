package analytics

import (
	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/analytics"
)

type Handler struct{ service *analytics.Service }

func NewHandler(s *analytics.Service, _ ...bool) *Handler { return &Handler{service: s} }
func (h *Handler) Register(api huma.API)                  { h.registerCommerce(api); h.registerConsent(api) }
func mapError(err error) error                            { return wooerr.Map(err) }
