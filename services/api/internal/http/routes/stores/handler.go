package stores

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/stores"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct {
	stores *stores.Service
	// exports bounds the archives this process streams at once; exporting
	// holds the stores with one running.
	exports   chan struct{}
	exporting sync.Map
	// archives and erasures are the owner's persistent exit archive and
	// erasure requests; archiveReads bounds the volumes (at most 8 MiB each)
	// this process holds in memory for downloads.
	archives     stores.Archives
	erasures     stores.Erasures
	archiveReads chan struct{}
	// creations limits repeated setup requests.
	creations *platformhttp.WindowLimiter
	logger    *slog.Logger
}

func NewHandler(svc *stores.Service) *Handler {
	return &Handler{stores: svc, creations: &platformhttp.WindowLimiter{Limit: 5, Window: time.Hour}, exports: make(chan struct{}, maxConcurrentExports), archiveReads: make(chan struct{}, maxConcurrentArchiveReads), logger: slog.Default()}
}

// WithPrivacy sets the owner exit archive and erasure request services. An
// archive service without object storage answers 503 to requests and downloads.
func (h *Handler) WithPrivacy(archives stores.Archives, erasures stores.Erasures) *Handler {
	h.archives, h.erasures = archives, erasures
	return h
}

// WithLogger sets where failures after a response started are reported.
func (h *Handler) WithLogger(logger *slog.Logger) *Handler {
	if logger != nil {
		h.logger = logger
	}
	return h
}

type StoreSummary struct {
	SetupCompleted bool      `json:"setup_completed"`
	ID             uuid.UUID `json:"id"`
	Name           string    `json:"name"`
	Role           string    `json:"role"`
	StorefrontURL  string    `json:"storefront_url" doc:"The store on its primary domain; empty when it has none"`
	CreatedAt      time.Time `json:"created_at"`
}

type Domain struct {
	Host         string `json:"host"`
	Kind         string `json:"kind" enum:"platform,custom"`
	URL          string `json:"url"`
	Primary      bool   `json:"primary" doc:"The domain shoppers and the store's links use. Exactly one domain is primary."`
	ServesMarket bool   `json:"serves_market" doc:"A market is served on this domain, so it does not redirect to the primary domain"`
}

type primaryDomainInput struct {
	Body struct {
		Host string `json:"host" minLength:"1" maxLength:"253" doc:"One of the store's domains"`
	}
}

type orderEmailCheck struct {
	Code    string `json:"code" enum:"order_email"`
	Status  string `json:"status" enum:"pass,warning"`
	Message string `json:"message"`
	Reason  string `json:"reason,omitempty" enum:"no_provider,provider_unverified,managed_pending,provider_state_unknown"`
}

func toOrderEmail(c stores.LaunchCheck) orderEmailCheck {
	return orderEmailCheck{Code: c.Code, Status: c.Status, Message: c.Message, Reason: c.Reason}
}

type Store struct {
	OrderEmail orderEmailCheck `json:"order_email"`
	ID         uuid.UUID       `json:"id"`
	Name       string          `json:"name"`
	CreatedAt  time.Time       `json:"created_at"`
	Domains    []Domain        `json:"domains"`
}

type createdStore struct {
	Store Store `json:"store"`
}

func toStore(s stores.Store) Store {
	out := Store{OrderEmail: toOrderEmail(s.OrderEmail), ID: s.ID, Name: s.Name, CreatedAt: s.CreatedAt, Domains: make([]Domain, 0, len(s.Domains))}
	for _, d := range s.Domains {
		out.Domains = append(out.Domains, Domain{Host: d.Host, Kind: d.Kind, URL: d.URL, Primary: d.Primary, ServesMarket: d.ServesMarket})
	}
	return out
}

type listOutput struct {
	Body platformhttp.Envelope[[]StoreSummary]
}

type storeOutput struct {
	Body platformhttp.Envelope[Store]
}

type createOutput struct {
	Status int
	Body   platformhttp.Envelope[createdStore]
}

type shopOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[Shop]
}

type createInput struct {
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"100"`
	}
}

type renameInput struct {
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"100"`
	}
}

func (h *Handler) Register(api huma.API) {
	h.registerExit(api)
	h.registerExport(api)
	h.registerExitArchive(api)
	h.registerErasures(api)
	h.registerScanner(api)
	h.registerPerformance(api)
	h.registerPassword(api)
	h.registerSetup(api)
	registerUpdates(api)
	huma.Register(api, huma.Operation{
		OperationID: "listStores", Method: http.MethodGet, Path: "/api/v1/stores",
		Summary: "Stores the signed-in user can open", Tags: []string{"stores"}, Errors: []int{http.StatusUnauthorized},
	}, h.list)
	huma.Register(api, huma.Operation{
		OperationID: "createStore", Method: http.MethodPost, Path: "/api/v1/stores",
		Summary:     "Create a store",
		Description: "The signed-in user becomes its owner. The store gets a platform host and the starter theme as its selected theme, and serves behind its generated storefront password until the owner opens it. The instance must have no existing owner.",
		Tags:        []string{"stores"}, DefaultStatus: http.StatusCreated,
		Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity, http.StatusTooManyRequests},
	}, h.create)
	huma.Register(api, huma.Operation{
		OperationID: "getStore", Method: http.MethodGet, Path: "/api/v1/store",
		Summary: "The current store and its domains",
		Tags:    []string{"stores"}, Errors: []int{http.StatusUnauthorized, http.StatusForbidden},
	}, h.get)
	huma.Register(api, huma.Operation{
		OperationID: "updateStore", Method: http.MethodPatch, Path: "/api/v1/store",
		Summary: "Rename the current store",
		Tags:    []string{"stores"}, Errors: []int{http.StatusUnauthorized, http.StatusForbidden},
	}, h.rename)
	huma.Register(api, huma.Operation{
		OperationID: "setPrimaryDomain", Method: http.MethodPut, Path: "/api/v1/store/primary-domain",
		Summary:     "Make one of the store's domains its primary domain",
		Description: "The other domains then redirect to it, except a domain a market is served on, and the store's links use it. Naming the current primary domain changes nothing.",
		Tags:        []string{"stores"}, Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity},
	}, h.setPrimaryDomain)
	huma.Register(api, huma.Operation{
		OperationID: "updateInventorySettings", Method: http.MethodPut, Path: "/api/v1/store/inventory",
		Summary: "Set whether platform inventory updates are prevented", Description: "Merchant-controlled, off by default; stock writes are refused while it is on.",
		Tags: []string{"stores"}, Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout},
	}, h.updateInventorySettings)
	huma.Register(api, huma.Operation{
		OperationID: "getShop", Method: http.MethodGet, Path: "/api/v1/store/shop",
		Summary: "The store's commerce settings", Description: "Currency, decimals, units, timezone and the inventory switch, read from the store's own settings.",
		Tags: []string{"stores"}, Errors: []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable, http.StatusGatewayTimeout},
	}, h.shop)
}

func (h *Handler) list(ctx context.Context, _ *struct{}) (*listOutput, error) {
	if _, ok := identity.Support(ctx); ok {
		summary, err := h.stores.SupportSummary(ctx)
		if err != nil {
			return nil, err
		}
		return &listOutput{Body: platformhttp.Data([]StoreSummary{{ID: summary.ID, Name: summary.Name, CreatedAt: summary.CreatedAt, Role: summary.Role}})}, nil
	}
	userID, err := identity.User(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.stores.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]StoreSummary, 0, len(list))
	for _, s := range list {
		out = append(out, StoreSummary{SetupCompleted: s.SetupCompleted, ID: s.ID, Name: s.Name, Role: s.Role, StorefrontURL: s.StorefrontURL, CreatedAt: s.CreatedAt})
	}
	return &listOutput{Body: platformhttp.Data(out)}, nil
}

func (h *Handler) create(ctx context.Context, in *createInput) (*createOutput, error) {
	userID, err := identity.User(ctx)
	if err != nil {
		return nil, err
	}
	if !h.creations.Allow(userID.String(), time.Now()) {
		return nil, platformhttp.NewHumaError(http.StatusTooManyRequests, "store_creation_throttled", "Too many new stores; try again later")
	}
	store, err := h.stores.Create(ctx, userID, in.Body.Name)
	if err != nil {
		return nil, mapError(err)
	}
	return &createOutput{Status: http.StatusCreated, Body: platformhttp.Data(createdStore{Store: toStore(store)})}, nil
}

func (h *Handler) get(ctx context.Context, _ *struct{}) (*storeOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	store, err := h.stores.Get(ctx, storeID)
	if err != nil {
		return nil, mapError(err)
	}
	return &storeOutput{Body: platformhttp.Data(toStore(store))}, nil
}

func (h *Handler) rename(ctx context.Context, in *renameInput) (*storeOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	store, err := h.stores.Rename(ctx, storeID, in.Body.Name)
	if err != nil {
		return nil, mapError(err)
	}
	return &storeOutput{Body: platformhttp.Data(toStore(store))}, nil
}

func (h *Handler) setPrimaryDomain(ctx context.Context, in *primaryDomainInput) (*storeOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := h.stores.SetPrimaryDomain(ctx, actor, in.Body.Host); err != nil {
		return nil, mapError(err)
	}
	store, err := h.stores.Get(ctx, actor.StoreID)
	if err != nil {
		return nil, mapError(err)
	}
	return &storeOutput{Body: platformhttp.Data(toStore(store))}, nil
}

func (h *Handler) shop(ctx context.Context, _ *struct{}) (*shopOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	shop, err := h.stores.Shop(ctx, storeID)
	if err != nil {
		return nil, mapError(err)
	}
	return &shopOutput{CacheControl: "private, no-store", Body: platformhttp.Data(shopDTO(shop))}, nil
}

func mapError(err error) error {
	switch {
	case errors.Is(err, stores.ErrInPlaceDomainConnected):
		return platformhttp.NewHumaError(409, "inplace_domain_connected", err.Error())
	case errors.Is(err, stores.ErrDomainNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "domain_not_found", "The store has no such domain")
	case errors.Is(err, stores.ErrDomainServesMarket):
		return platformhttp.NewHumaError(http.StatusConflict, "domain_serves_market", "A market is served on this domain. Remove it from the market in Markets first.")
	case errors.Is(err, stores.ErrDomainInput):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "domain_invalid", "Give one of the store's domains as a lowercase host name")
	case errors.Is(err, stores.ErrExitBlocked):
		return platformhttp.NewHumaError(409, "store_exit_blocked", stores.ErrExitBlocked.Error())
	case errors.Is(err, stores.ErrExitAcknowledgement):
		return platformhttp.NewHumaError(422, "native_fallback_confirmation_required", err.Error())
	case errors.Is(err, stores.ErrStoreLimit):
		return platformhttp.NewHumaError(http.StatusForbidden, "store_limit", err.Error())
	case errors.Is(err, stores.ErrNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "store_not_found", err.Error())
	}
	return err
}

func (h *Handler) updateInventorySettings(ctx context.Context, in *inventorySettingsInput) (*inventorySettingsOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	saved, err := h.stores.UpdateInventorySettings(ctx, storeID, in.Body.ReadOnly)
	if err != nil {
		return nil, mapError(err)
	}
	return &inventorySettingsOutput{CacheControl: "private, no-store", Body: platformhttp.Data(ShopInventoryPolicy{ReadOnly: saved.ReadOnly})}, nil
}
