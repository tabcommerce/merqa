// Package developer registers the only endpoints that accept CLI bearer grants.
package developer

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/developer"
	"tabcommerce.io/api/internal/modules/editor"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/clientip"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct {
	uploadBodies chan struct{}
	// storeUploads counts the large-body slots each store holds.
	storeUploads   map[uuid.UUID]int
	storeUploadsMu sync.Mutex
	clientIP       clientip.Resolver
	startLimit     platformhttp.WindowLimiter
	service        *module.Service
	themes         *themes.Service
	editor         *editor.Service
	storefront     func(context.Context, uuid.UUID) (string, error)
	// feature checks the store's plan (cloud, billing.md "Plan features"); nil allows.
	feature func(context.Context, uuid.UUID, string) error
}

// WithFeatureCheck refuses theme CLI requests whose store's plan lacks theme_code.
func (h *Handler) WithFeatureCheck(check func(context.Context, uuid.UUID, string) error) *Handler {
	h.feature = check
	return h
}

func NewHandler(s *module.Service, t *themes.Service, e *editor.Service) *Handler {
	return &Handler{
		uploadBodies: make(chan struct{}, 4), service: s, themes: t, editor: e,
		startLimit: platformhttp.WindowLimiter{Limit: deviceStartsPerSource, Window: deviceStartWindow, MaxKeys: deviceStartSources},
	}
}

// WithClientIP sets how the client address is found behind trusted proxies
// (the zero resolver trusts loopback and reads X-Forwarded-For).
func (h *Handler) WithClientIP(resolver clientip.Resolver) *Handler {
	h.clientIP = resolver
	return h
}

// WithStorefront resolves the store's live storefront origin for whoami, so
// a local theme preview can send cart requests to the store's real cart.
func (h *Handler) WithStorefront(resolve func(context.Context, uuid.UUID) (string, error)) *Handler {
	h.storefront = resolve
	return h
}

type startInput struct {
	Body struct {
		DeviceName string   `json:"device_name" minLength:"1" maxLength:"80"`
		Scopes     []string `json:"scopes" minItems:"1" maxItems:"4" uniqueItems:"true"`
	}
}
type attemptOutput struct {
	Body platformhttp.Envelope[module.Attempt]
}
type decisionInput struct {
	Body struct {
		UserCode string `json:"user_code" minLength:"16" maxLength:"19"`
		Approve  bool   `json:"approve"`
	}
}
type inspectInput struct {
	Body struct {
		UserCode string `json:"user_code" minLength:"16" maxLength:"19"`
	}
}
type approvalOutput struct {
	Body platformhttp.Envelope[module.Approval]
}
type pollInput struct {
	Body struct {
		DeviceCode string `json:"device_code" minLength:"43" maxLength:"43"`
	}
}
type refreshInput struct {
	Body struct {
		RefreshToken string `json:"refresh_token" minLength:"43" maxLength:"43"`
	}
}
type tokenOutput struct {
	Body platformhttp.Envelope[module.Tokens]
}
type BearerInput struct {
	Authorization string `header:"Authorization" maxLength:"128"`
}

// Identity is the bearer's identity plus the store's live storefront
// origin ("" while the store is paused or has no platform host).
type Identity struct {
	module.Identity
	StorefrontOrigin string `json:"storefront_origin,omitempty"`
}
type identityOutput struct {
	Body platformhttp.Envelope[Identity]
}
type devicesOutput struct {
	Body platformhttp.Envelope[[]module.Device]
}
type revokeInput struct {
	DeviceID uuid.UUID `path:"device_id"`
}

func (h *Handler) Register(api huma.API) {
	h.registerThemes(api)
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/developer" + path, Summary: summary, Tags: []string{"developer"}, MaxBodyBytes: 2048, Errors: []int{401, 409, 410, 422, 503}, Middlewares: huma.Middlewares{func(ctx huma.Context, next func(huma.Context)) {
			ctx.SetHeader("Cache-Control", "private, no-store")
			ctx.SetHeader("Referrer-Policy", "no-referrer")
			next(ctx)
		}}}
	}
	huma.Register(api, op("inspectDeveloperAuthorization", "POST", "/inspect", "Read device approval details using a browser session"), h.inspect)
	startOp := op("startDeveloperAuthorization", "POST", "/authorization", "Start bounded device authorization")
	startOp.Middlewares = append(startOp.Middlewares, h.startLimitMiddleware(api))
	huma.Register(api, startOp, h.start)
	huma.Register(api, op("decideDeveloperAuthorization", "POST", "/decision", "Approve or deny a device using a browser session"), h.decide)
	huma.Register(api, op("exchangeDeveloperAuthorization", "POST", "/token", "Exchange an approved device authorization once"), h.poll)
	huma.Register(api, op("refreshDeveloperAuthorization", "POST", "/refresh", "Rotate device tokens; replay revokes the family"), h.refresh)
	huma.Register(api, op("getDeveloperIdentity", "GET", "/whoami", "Resolve a developer-only bearer grant"), h.whoami)
	huma.Register(api, op("listDeveloperDevices", "GET", "/devices", "List the browser user's devices"), h.devices)
	huma.Register(api, op("revokeDeveloperDevice", "DELETE", "/devices/{device_id}", "Revoke the browser user's device"), h.revoke)
	huma.Register(api, op("logoutDeveloperDevice", "POST", "/logout", "Revoke the current bearer device"), h.logout)
}
func (h *Handler) start(ctx context.Context, in *startInput) (*attemptOutput, error) {
	a, err := h.service.Start(ctx, in.Body.DeviceName, in.Body.Scopes)
	if err != nil {
		return nil, mapError(err)
	}
	return &attemptOutput{Body: platformhttp.Data(a)}, nil
}
func (h *Handler) decide(ctx context.Context, in *decisionInput) (*struct{}, error) {
	user, err := identity.User(ctx)
	if err != nil {
		return nil, err
	}
	var store uuid.UUID
	if in.Body.Approve {
		store, err = identity.Store(ctx)
		if err != nil {
			return nil, err
		}
	} else if s, serr := identity.Store(ctx); serr == nil {
		store = s
	}
	return nil, mapError(h.service.Decide(ctx, user, store, in.Body.UserCode, in.Body.Approve))
}
func (h *Handler) poll(ctx context.Context, in *pollInput) (*tokenOutput, error) {
	token, err := h.service.Poll(ctx, in.Body.DeviceCode)
	if err != nil {
		return nil, mapError(err)
	}
	return &tokenOutput{Body: platformhttp.Data(token)}, nil
}
func (h *Handler) refresh(ctx context.Context, in *refreshInput) (*tokenOutput, error) {
	token, err := h.service.Refresh(ctx, in.Body.RefreshToken)
	if err != nil {
		return nil, mapError(err)
	}
	return &tokenOutput{Body: platformhttp.Data(token)}, nil
}
func (h *Handler) bearer(ctx context.Context, in *BearerInput) (module.Identity, error) {
	return h.bearerScope(ctx, in, "theme.read")
}
func (h *Handler) bearerScope(ctx context.Context, in *BearerInput, scope string) (module.Identity, error) {
	fields := strings.Fields(in.Authorization)
	if len(fields) != 2 || fields[0] != "Bearer" {
		return module.Identity{}, mapError(module.ErrUnauthorized)
	}
	id, err := h.service.Authorize(ctx, fields[1], scope)
	if err != nil {
		return id, mapError(err)
	}
	if h.feature != nil {
		if err := h.feature(ctx, id.StoreID, "theme_code"); err != nil {
			return module.Identity{}, err
		}
	}
	return id, nil
}
func (h *Handler) whoami(ctx context.Context, in *BearerInput) (*identityOutput, error) {
	id, err := h.bearer(ctx, in)
	if err != nil {
		return nil, err
	}
	out := Identity{Identity: id}
	if h.storefront != nil {
		origin, err := h.storefront(ctx, id.StoreID)
		if err != nil {
			return nil, mapError(err)
		}
		out.StorefrontOrigin = origin
	}
	return &identityOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) logout(ctx context.Context, in *BearerInput) (*struct{}, error) {
	id, err := h.bearer(ctx, in)
	if err != nil {
		return nil, err
	}
	return nil, mapError(h.service.Revoke(ctx, id.UserID, id.DeviceID))
}
func (h *Handler) devices(ctx context.Context, _ *struct{}) (*devicesOutput, error) {
	user, err := identity.User(ctx)
	if err != nil {
		return nil, err
	}
	devices, err := h.service.Devices(ctx, user)
	if err != nil {
		return nil, mapError(err)
	}
	return &devicesOutput{Body: platformhttp.Data(devices)}, nil
}
func (h *Handler) revoke(ctx context.Context, in *revokeInput) (*struct{}, error) {
	user, err := identity.User(ctx)
	if err != nil {
		return nil, err
	}
	return nil, mapError(h.service.Revoke(ctx, user, in.DeviceID))
}
func mapError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, module.ErrInvalid):
		return platformhttp.NewHumaError(422, "invalid_authorization", err.Error())
	case errors.Is(err, module.ErrPending):
		return platformhttp.NewHumaError(409, "authorization_pending", err.Error())
	case errors.Is(err, module.ErrSlowDown):
		return platformhttp.NewHumaError(409, "slow_down", err.Error())
	case errors.Is(err, module.ErrClosed):
		return platformhttp.NewHumaError(410, "authorization_closed", err.Error())
	case errors.Is(err, module.ErrUnauthorized):
		return platformhttp.NewHumaError(http.StatusUnauthorized, "device_unauthorized", err.Error())
	default:
		return platformhttp.NewHumaError(503, "authorization_unavailable", "Device authorization is temporarily unavailable")
	}
}

func (h *Handler) inspect(ctx context.Context, in *inspectInput) (*approvalOutput, error) {
	if _, err := identity.User(ctx); err != nil {
		return nil, err
	}
	a, err := h.service.Inspect(ctx, in.Body.UserCode)
	if err != nil {
		return nil, mapError(err)
	}
	return &approvalOutput{Body: platformhttp.Data(a)}, nil
}

// Anonymous device starts are bounded per client address so one source cannot
// fill the global cap of pending attempts (module.Start) and lock everyone out
// of `theme login`. Per process, like the account mail limit.
const (
	deviceStartsPerSource = 10
	deviceStartWindow     = 10 * time.Minute
	deviceStartSources    = 4096
)

func (h *Handler) startLimitMiddleware(api huma.API) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		if !h.startLimit.Allow(platformhttp.ClientKey(ctx, h.clientIP), time.Now()) {
			_ = huma.WriteErr(api, ctx, http.StatusTooManyRequests, "Too many device authorizations from this address; try again later")
			return
		}
		next(ctx)
	}
}
