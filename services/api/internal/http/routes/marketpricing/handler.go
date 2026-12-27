package marketpricing

import (
	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/modules/marketpricing"
)

// Each market consumes one catalog. Price commands always name the catalog.
type Handler struct{ service *marketpricing.Service }

func NewHandler(s *marketpricing.Service) *Handler { return &Handler{service: s} }

func (h *Handler) Register(api huma.API) {
	h.registerCatalogs(api)
	h.registerPriceLists(api)
}
