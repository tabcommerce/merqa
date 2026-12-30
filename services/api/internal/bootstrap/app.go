package bootstrap

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes"
	accountroutes "tabcommerce.io/api/internal/http/routes/account"
	"tabcommerce.io/api/internal/http/routes/health"
	notificationroutes "tabcommerce.io/api/internal/http/routes/notifications"
	"tabcommerce.io/api/internal/http/routes/oauth"
	"tabcommerce.io/api/internal/http/routes/publicapi"
	wooroutes "tabcommerce.io/api/internal/http/routes/woocompat"
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/modules/externalapps"
	"tabcommerce.io/api/internal/modules/feeds"
	forms "tabcommerce.io/api/internal/modules/forms"
	notificationsmodule "tabcommerce.io/api/internal/modules/notifications"
	"tabcommerce.io/api/internal/modules/purchases"
	woomodule "tabcommerce.io/api/internal/modules/woocompat"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/domain/notifications"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/domain/support"
	"tabcommerce.io/domain/supportwake"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/wake"
)

// App owns the dependencies shared by the API and its in-process callers.
type App struct {
	Modules        func() *modules.Services
	ServiceContext *svc.ServiceContext
	Server         *http.Server
}

func NewApp(ctx context.Context, hooks ...platformevents.CustomerHook) (*App, error) {
	config, err := svc.NewConfig()
	if err != nil {
		return nil, err
	}
	ctx, err = renderContext(ctx)
	if err != nil {
		return nil, err
	}
	serviceContext, err := svc.NewServiceContext(ctx, config)
	if err != nil {
		return nil, err
	}

	if len(hooks) != 0 {
		serviceContext.CustomerHook = hooks[0]
	}
	externalapps.New(serviceContext.DB, config.AdminOrigin, serviceContext.Now).PurgeDue(ctx)
	services := sync.OnceValue(func() *modules.Services { return NewModules(serviceContext) })
	server := platformhttp.NewServer(config.Address, routerWithModules(serviceContext, services))
	server.WriteTimeout = 120 * time.Second
	server.BaseContext = func(net.Listener) context.Context { return ctx }
	return &App{Modules: services, ServiceContext: serviceContext, Server: server}, nil
}

// Only catch construction failures. Request panics still go through the usual
// middleware. Publish a stable failure instead of retrying a broken registry.
func lazyHandler(logger *slog.Logger, build func() http.Handler) http.Handler {
	load := sync.OnceValue(func() (h http.Handler) {
		defer func() {
			if cause := recover(); cause != nil {
				logger.Error("API assembly failed", "cause", cause, "stack", string(debug.Stack()))
				h = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					platformhttp.WriteError(w, http.StatusInternalServerError, "internal_server_error", "API unavailable")
				})
			}
		}()
		return build()
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { load().ServeHTTP(w, r) })
}

func newRouter(sc *svc.ServiceContext) http.Handler {
	return routerWithModules(sc, func() *modules.Services { return NewModules(sc) })
}

func routerWithModules(sc *svc.ServiceContext, services func() *modules.Services) http.Handler {
	openapi.Configure(sc.Logger)
	api := lazyHandler(sc.Logger, func() http.Handler { return mountRouter(sc, services()) })
	// The Admin database probe is public. Keep even this probe independent
	// of the business modules, like the server's /healthz and /readyz.
	probe := lazyHandler(sc.Logger, func() http.Handler {
		router := chi.NewRouter()
		guard := &feeds.Service{Origin: sc.Config.FeedsPublicOrigin, SharedHost: sc.Config.FeedsShareHost}
		router.Use(guard.Host(sc.Logger), chimiddleware.RequestID, chimiddleware.Recoverer, platformhttp.RequestLog(sc.Logger))
		health.NewHandler(health.Deps{Ping: sc.DB.Ping}).Register(openapi.NewAPI(router, "production", sc.Logger))
		return router
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/health" {
			probe.ServeHTTP(w, r)
			return
		}
		api.ServeHTTP(w, r)
	})
}

func buildRouter(serviceContext *svc.ServiceContext) chi.Router {
	return mountRouter(serviceContext, NewModules(serviceContext))
}

func mountRouter(serviceContext *svc.ServiceContext, services *modules.Services) chi.Router {
	config := serviceContext.Config
	router := chi.NewRouter()
	services.Recovery.BindCommerce(serviceContext.DB)
	router.Use(services.Feeds.Host(serviceContext.Logger))
	router.Use(chimiddleware.RequestID)
	router.Use(chimiddleware.Recoverer)
	router.Use(platformhttp.RequestLog(serviceContext.Logger))
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			if key := r.Header.Get("X-Merqa-Idempotency-Key"); key != "" {
				ctx = command.WithKey(ctx, key)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	})
	// Browsers' cross-site writes are refused (Sec-Fetch-Site / Origin), so
	// the session cookie cannot be ridden from merchant storefront hosts.
	csrf := http.NewCrossOriginProtection()
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		platformhttp.WriteError(w, http.StatusForbidden, "cross_origin_request", "cross-origin request refused")
	}))
	// The Merqa Host console posts its sign-in ticket from another site; the signed, single-use
	// ticket is the credential and the route reads no cookie (host-sso.md).
	csrf.AddInsecureBypassPattern("POST " + accountroutes.HostSignInPath)
	// OAuth exchanges authenticate only by grant and never use the browser session.
	csrf.AddInsecureBypassPattern("POST " + oauth.TokenPath)
	csrf.AddInsecureBypassPattern("POST " + oauth.RevokePath)
	router.Use(csrf.Handler)
	// Dispatch before Chi matches paths so each subrouter sees the original
	// path and records the actual route pattern. Feeds and CSRF stay outermost.
	public := lazyHandler(serviceContext.Logger, func() http.Handler {
		publicRouter := chi.NewRouter()
		pub := publicapi.NewHandler(services.Integrations, services.Products, services.Content, services.Discounts, services.Stores.PublicShop).WithAppFields(services.CustomData).WithMarkets(publicMarkets(serviceContext, services)).WithOrders(services.Orders).WithAnalytics(services.Analytics).WithRecoveries(services.Recovery).WithPurchases(purchases.New(serviceContext.DB)).WithSubscriptions(services.Subscriptions).WithCustomers(services.Customers).WithReviews(services.Reviews).WithFeatureCheck(services.FeatureCheck).
			WithSupport(support.New(serviceContext.DB, config.AssetsDir)).WithSupportWake(supportwake.New(serviceContext.DB, serviceContext.SealingKey))
		publicRoutes := openapi.NewPublicAPI(publicRouter, config.Environment, serviceContext.Logger)
		pub.Register(publicRoutes)
		pub.RegisterForms(publicRoutes, forms.New(serviceContext.DB))
		publicRouter.Handle("/mcp", pub.MCP(config.AdminOrigin))
		return publicRouter
	})
	session := identity.Middleware(services.Accounts.ResolveAdmin, config.SecureCookies)
	var admin http.Handler
	if config.Environment != "development" {
		admin = groupedAdmin(serviceContext, NewRegistry(serviceContext, services), session)
	}
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/api/public/"):
				public.ServeHTTP(w, r)
			case admin != nil && strings.HasPrefix(r.URL.Path, "/api/v1/"):
				admin.ServeHTTP(w, r)
			default:
				next.ServeHTTP(w, r)
			}
		})
	})
	router.Get(oauth.ProtectedPath, oauth.ProtectedResource(config.AdminOrigin))
	router.Get(oauth.DiscoveryPath, oauth.Discovery(config.AdminOrigin))
	router.Post(oauth.TokenPath, oauth.TokenHandler(services.ExternalApps, config.ClientIP))
	router.Get(oauth.JWKSPath, oauth.JWKSHandler(services.ExternalApps))
	router.Post(oauth.RevokePath, oauth.RevokeHandler(services.ExternalApps, config.ClientIP))
	router.Method(http.MethodPost, accountroutes.HostSignInPath, accountroutes.NewHandler(services.Accounts, config.SecureCookies).WithClientIP(config.ClientIP).HostSignIn(serviceContext.Logger))
	// The store's Resend account posts bounces and complaints here, signed with the saved secret
	// (notifications.md "Bounces and complaints"). No session: the signature is the credential.
	router.Post(notificationsmodule.ResendWebhookPath, services.Notifications.ResendWebhook(serviceContext.Now).ServeHTTP)
	if key := config.CustomerCodeMailKey; notifications.CustomerLetterMAC(key, nil) != "" {
		router.Post(notifications.CustomerCodePath, notificationroutes.CustomerCodeHandler(services.Notifications, key, serviceContext.Now))
	}

	// The Woo connector accepts its canonical HTTPS authority on the Admin surface.
	if origin, err := url.Parse(config.AdminOrigin); err == nil && origin.Scheme == "https" && origin.Host != "" {
		router.Handle(wooroutes.Prefix+"*", wooroutes.New(origin.Host, services.Integrations, &woomodule.Service{Products: services.Products, Orders: services.Orders}))
	}

	adminRouter := router.With(session)
	// Local-volume uploads keep the address /media/{sha256}/{filename}; the Admin shows them to its members.
	adminRouter.Handle("/media/*", services.Media.AdminFiles(func(ctx context.Context) bool {
		_, err := identity.Store(ctx)
		return err == nil
	}))

	if config.Environment == "development" {
		NewRegistry(serviceContext, services).Register(openapi.NewAPI(adminRouter, config.Environment, serviceContext.Logger))
	}
	for _, mount := range composition.Mounts {
		mount(serviceContext, services, router)
	}
	return router
}

func groupedAdmin(sc *svc.ServiceContext, registry *routes.Registry, session func(http.Handler) http.Handler) http.Handler {
	byRoot := map[string]http.Handler{}
	var remaining http.Handler
	for _, group := range registry.Groups() {
		h := lazyHandler(sc.Logger, func() http.Handler {
			router := chi.NewRouter()
			api := openapi.NewAPI(router.With(session), sc.Config.Environment, sc.Logger)
			registry.RegisterGroup(api, group)
			return router
		})
		if len(group.Roots) == 0 {
			remaining = h
		}
		for _, root := range group.Roots {
			byRoot[root] = h
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		root, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/v1/"), "/")
		h := byRoot[root]
		if h == nil {
			h = remaining
		}
		h.ServeHTTP(w, r)
	})
}

func Run(ctx context.Context) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Install the timer before opening the writer pool so committed media
	// operations signal the same scheduler that runs recovery.
	timer := wake.New(0)
	ctx = wake.WithScheduler(ctx, timer)
	app, err := NewApp(ctx)
	if err != nil {
		return err
	}
	defer app.ServiceContext.Close()
	if err := app.Modules().Media.RegisterCleanup(timer, app.ServiceContext.Logger); err != nil {
		return err
	}
	var background sync.WaitGroup
	background.Go(func() { app.Modules().ExternalApps.RunUpdates(ctx) })
	background.Go(func() { _ = timer.Run(wake.WorkerContext(ctx)) })
	defer func() { stop(); background.Wait() }()
	return platformhttp.Serve(ctx, app.Server, app.ServiceContext.Logger)
}
