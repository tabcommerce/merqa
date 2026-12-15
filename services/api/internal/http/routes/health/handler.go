package health

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	platformhttp "tabcommerce.io/platform/http"
)

type Deps struct {
	Ping func(context.Context) error
}

type Handler struct {
	deps Deps
}

func NewHandler(deps Deps) *Handler {
	return &Handler{deps: deps}
}

type Status struct {
	Status   string `json:"status" enum:"ok"`
	Database string `json:"database" enum:"ok"`
}

type getOutput struct {
	Body platformhttp.Envelope[Status]
}

func (h *Handler) Register(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getHealth",
		Method:      http.MethodGet,
		Path:        "/api/v1/health",
		Summary:     "Report process liveness and database reachability",
		Tags:        []string{"system"},
		Errors:      []int{http.StatusServiceUnavailable},
	}, h.get)
}

func (h *Handler) get(ctx context.Context, _ *struct{}) (*getOutput, error) {
	if err := h.deps.Ping(ctx); err != nil {
		return nil, huma.Error503ServiceUnavailable("database unreachable", err)
	}
	return &getOutput{Body: platformhttp.Data(Status{Status: "ok", Database: "ok"})}, nil
}
