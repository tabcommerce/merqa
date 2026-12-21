// Package imports exposes the store's migration session to the Admin: pairing with a read-only
// source, the preview and the job status (packages/contracts/imports.md).
package imports

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/imports"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ s *module.Service }

func NewHandler(s *module.Service) *Handler { return &Handler{s} }

func actor(ctx context.Context) (audit.Actor, error) {
	a, err := identity.Access(ctx)
	if err != nil {
		return audit.Actor{}, err
	}
	if !a.Can("settings.manage") {
		return audit.Actor{}, platformhttp.NewHumaError(403, "permission_denied", "Store settings permission required.")
	}
	return identity.Actor(ctx)
}

// sourceError answers a failed source read with its class as the code. Each call is spelled out
// so the error catalog lists every code.
func sourceError(class string) error {
	switch class {
	case module.SourceURLInvalid:
		return platformhttp.NewHumaError(422, "import_source_url_invalid", "Enter a public WordPress HTTPS address or the original Shopify HTTPS domain.")
	case module.SourceUnreachable:
		return platformhttp.NewHumaError(502, "import_source_connect_failed", "The site could not be reached.")
	case module.SourceTimeout:
		return platformhttp.NewHumaError(504, "import_source_timeout_failed", "The site did not answer in time.")
	case module.SourceRedirected:
		return platformhttp.NewHumaError(502, "import_source_redirect_refused", "The address redirects. Enter the address the site finally answers on.")
	case module.SourceReaderMissing:
		return platformhttp.NewHumaError(502, "import_source_reader_not_found", "The REST API did not answer at this address.")
	case module.SourcePairingRejected:
		return platformhttp.NewHumaError(502, "import_source_pairing_refused", "Check WooCommerce authorization or Shopify app credentials and read permissions.")
	case module.SourceInvalid:
		return platformhttp.NewHumaError(502, "import_source_invalid", "The site sent an answer Merqa does not accept.")
	}
	return platformhttp.NewHumaError(502, "import_source_unavailable", "The site could not read its data.")
}

func routeError(err error) error {
	var source *module.SourceError
	switch {
	case errors.Is(err, module.ErrAdminHTTPSRequired):
		return platformhttp.NewHumaError(422, "import_admin_https_required", "Open Merqa Admin at a public HTTPS address so WooCommerce can send its authorization.")
	case errors.Is(err, module.ErrCurrencyMismatch):
		return platformhttp.NewHumaError(422, "import_currency_mismatch", "Match the Merqa store currency to the source store before importing prices.")
	case errors.As(err, &source):
		return sourceError(source.Class)
	case errors.Is(err, module.ErrSessionMissing):
		return platformhttp.NewHumaError(404, "import_session_not_found", "There is no migration session.")
	case errors.Is(err, module.ErrSessionOpen):
		return platformhttp.NewHumaError(409, "import_session_in_use", "A migration session is already open.")
	case errors.Is(err, module.ErrSessionConflict):
		return platformhttp.NewHumaError(409, "import_session_conflict", "The migration session changed. Load it again.")
	case errors.Is(err, module.ErrSessionExpired):
		return platformhttp.NewHumaError(410, "import_session_expired", "The migration session expired. End it and start a new one.")
	case errors.Is(err, module.ErrSessionNotConnected):
		return platformhttp.NewHumaError(409, "import_source_required", "Connect a source first.")
	case errors.Is(err, module.ErrJobState):
		return platformhttp.NewHumaError(409, "import_job_state_conflict", "The job's state does not allow this.")
	}
	return err
}

type sessionPath struct {
	ID string `path:"id" format:"uuid"`
}

type connectRequest struct {
	ID   string `path:"id" format:"uuid"`
	Body ConnectInput
}

type sessionCommand struct {
	ID   string `path:"id" format:"uuid"`
	Body CommandInput
}

type jobCommand struct {
	ID   string `path:"id" format:"uuid"`
	Job  string `path:"job" format:"uuid"`
	Body CommandInput
}

// An ID that is not a UUID names no session or job.
func parse(id string) uuid.UUID {
	parsed, _ := uuid.Parse(id)
	return parsed
}

type currentSessionOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.OptionalData[Session]
}

type wooCallbackResponse struct {
	Body struct {
		Success bool `json:"success"`
	}
}

// Decode the small callback ourselves so validation errors never echo a key.
func (h *Handler) completeWoo(ctx context.Context, in *struct{ RawBody []byte }) (*wooCallbackResponse, error) {
	var data struct {
		State  string `json:"user_id"`
		Scope  string `json:"key_permissions"`
		Key    string `json:"consumer_key"`
		Secret string `json:"consumer_secret"`
	}
	if json.Unmarshal(in.RawBody, &data) != nil || h.s.CompleteWoo(ctx, data.State, data.Scope, data.Key, data.Secret) != nil {
		return nil, platformhttp.NewHumaError(403, "import_source_pairing_refused", "WooCommerce authorization failed. Connect again.")
	}
	out := &wooCallbackResponse{}
	out.Body.Success = true
	return out, nil
}

func (h *Handler) Register(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "completeWooAuthorization", Method: "POST", Path: "/api/v1/imports/woo/callback",
		Summary: "Accept the one-time WooCommerce read-only grant", Tags: []string{"imports"},
		DefaultStatus: 200, MaxBodyBytes: 8192, Errors: []int{400, 403, 413},
	}, h.completeWoo)
	const path = "/api/v1/imports/sessions"
	op := func(id, method, path, summary string, status int, errs ...int) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: []string{"imports"}, DefaultStatus: status, Errors: append([]int{400, 401, 403, 404, 409, 410, 422}, errs...)}
	}
	answer := func(s module.Session, err error) (*response[Session], error) {
		if err != nil {
			return nil, routeError(err)
		}
		return &response[Session]{"private, no-store", platformhttp.Data(session(s))}, nil
	}
	currentOp := op("getImportSession", "GET", path+"/current", "Get the store's migration session, or null", 200)
	currentOp.Errors = []int{400, 401, 403, 422}
	huma.Register(api, currentOp, func(ctx context.Context, _ *struct{}) (*currentSessionOutput, error) {
		a, err := actor(ctx)
		if err != nil {
			return nil, err
		}
		out := &currentSessionOutput{CacheControl: "private, no-store"}
		current, err := h.s.CurrentSession(ctx, a.StoreID)
		if errors.Is(err, module.ErrSessionMissing) {
			return out, nil
		}
		if err != nil {
			return nil, routeError(err)
		}
		view := session(current)
		out.Body.Data = &view
		return out, nil
	})
	huma.Register(api, op("openImportSession", "POST", path, "Open a migration session", 201), func(ctx context.Context, _ *struct{}) (*response[Session], error) {
		a, err := actor(ctx)
		if err != nil {
			return nil, err
		}
		return answer(h.s.OpenSession(ctx, a))
	})
	huma.Register(api, op("endImportSession", "DELETE", path+"/{id}", "End the migration session and destroy its pairing", 204), func(ctx context.Context, in *sessionPath) (*struct{}, error) {
		a, err := actor(ctx)
		if err != nil {
			return nil, err
		}
		return nil, routeError(h.s.EndSession(ctx, a, parse(in.ID)))
	})
	huma.Register(api, op("connectImportSource", "PUT", path+"/{id}/source", "Verify and connect a read-only source", 200, 502, 504), func(ctx context.Context, in *connectRequest) (*response[Session], error) {
		a, err := actor(ctx)
		if err != nil {
			return nil, err
		}
		if app := in.Body.Shopify; app != nil {
			return answer(h.s.ConnectShopify(ctx, a, parse(in.ID), in.Body.Revision, in.Body.URL, app.ClientID, app.ClientSecret))
		}
		return answer(h.s.ConnectSource(ctx, a, parse(in.ID), in.Body.Revision, in.Body.URL))
	})
	huma.Register(api, op("startImportWrite", "POST", path+"/{id}/write", "Queue a native store import", 200), func(ctx context.Context, in *sessionCommand) (*response[Session], error) {
		a, err := actor(ctx)
		if err != nil {
			return nil, err
		}
		return answer(h.s.StartWrite(ctx, a, parse(in.ID), in.Body.Revision))
	})
	huma.Register(api, op("startImportPreview", "POST", path+"/{id}/preview", "Start a preview job", 200), func(ctx context.Context, in *sessionCommand) (*response[Session], error) {
		a, err := actor(ctx)
		if err != nil {
			return nil, err
		}
		return answer(h.s.StartPreview(ctx, a, parse(in.ID), in.Body.Revision))
	})
	huma.Register(api, op("advanceImportJob", "POST", path+"/{id}/jobs/{job}/advance", "Read the next source pages of a running job", 200), func(ctx context.Context, in *jobCommand) (*response[Session], error) {
		a, err := actor(ctx)
		if err != nil {
			return nil, err
		}
		return answer(h.s.AdvanceJob(ctx, a, parse(in.ID), parse(in.Job), in.Body.Revision))
	})
	for _, command := range []struct{ name, id, summary string }{
		{"stop", "stopImportJob", "Stop a running job at its saved cursor"},
		{"resume", "resumeImportJob", "Resume a stopped or failed job"},
	} {
		huma.Register(api, op(command.id, "POST", path+"/{id}/jobs/{job}/"+command.name, command.summary, 200), func(ctx context.Context, in *jobCommand) (*response[Session], error) {
			a, err := actor(ctx)
			if err != nil {
				return nil, err
			}
			return answer(h.s.CommandJob(ctx, a, parse(in.ID), parse(in.Job), in.Body.Revision, command.name))
		})
	}
}
