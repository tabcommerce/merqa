package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/placements"
	"tabcommerce.io/domain/platformevents"
	reviewmodel "tabcommerce.io/domain/reviews"
	"tabcommerce.io/domain/support"
	"tabcommerce.io/platform/assetstore"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/publichttp"
	"tabcommerce.io/platform/sealedbox"
	accountroutes "tabcommerce.io/storefront/internal/http/routes/account"
	cartroutes "tabcommerce.io/storefront/internal/http/routes/cart"
	catalogroutes "tabcommerce.io/storefront/internal/http/routes/catalog"
	challengeroutes "tabcommerce.io/storefront/internal/http/routes/challenge"
	customdataroutes "tabcommerce.io/storefront/internal/http/routes/customdata"
	formroutes "tabcommerce.io/storefront/internal/http/routes/forms"
	placementroutes "tabcommerce.io/storefront/internal/http/routes/placements"
	reviewroutes "tabcommerce.io/storefront/internal/http/routes/reviews"
	"tabcommerce.io/storefront/internal/http/routes/storefront"
	supportroutes "tabcommerce.io/storefront/internal/http/routes/support"
	unsubscriberoutes "tabcommerce.io/storefront/internal/http/routes/unsubscribe"
	"tabcommerce.io/storefront/internal/modules/account"
	"tabcommerce.io/storefront/internal/modules/cachepolicy"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/catalog"
	"tabcommerce.io/storefront/internal/modules/challenge"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/modules/customdata"
	"tabcommerce.io/storefront/internal/modules/events"
	"tabcommerce.io/storefront/internal/modules/fonts"
	"tabcommerce.io/storefront/internal/modules/forms"
	"tabcommerce.io/storefront/internal/modules/lastgood"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/modules/reviews"
	"tabcommerce.io/storefront/internal/modules/seo"
	"tabcommerce.io/storefront/internal/modules/sessions"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/modules/themecache"
	"tabcommerce.io/storefront/internal/modules/unsubscribe"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/svc"
	storefrontmedia "tabcommerce.io/storefront/media"
	"tabcommerce.io/themeproto"
	themefonts "tabcommerce.io/themeproto/fonts"
)

// Modules are the business modules one Storefront process runs.
type Modules struct {
	Placements *placements.Service
	Events     *events.Service
	Forms      *forms.Service
	Reviews    *reviews.Service
	Support    *support.Service
	// Unsubscribe performs one-click unsubscribes (notifications.md "One-click unsubscribe").
	Unsubscribe *unsubscribe.Service
	Cart        *cart.Service
	Account     *account.Service
	CustomData  *customdata.Service
	Catalog     *catalog.Service
	Challenge   *challengeroutes.Handler
	Sites       *sites.Service
	Themes      *themecache.Cache
	Pages       *pages.Service
	SEO         *seo.Service
	Sessions    *sessions.Collector
}

func NewModules(sc *svc.ServiceContext) *Modules {
	registerAppsConsumer(sc)
	if sc.Marketing.CustomerHook != nil {
		platformevents.Register(platformevents.Klaviyo)
	}
	siteService := sites.New(sites.Deps{DB: sc.DB, OverlayObjects: sc.ThemeObjects, Outage: sc.Outage})
	platformevents.Register(platformevents.Channels.With(func(ctx context.Context, e platformevents.Event) (bool, error) {
		return siteService.MetaConversionsEnabled(ctx, e.StoreID)
	}))

	consumer := &account.Native{CustomerHook: sc.Marketing.CustomerHook, DB: sc.DB, Key: sc.SealingKey, Now: sc.Now, Deliver: account.MailDelivery(sc.Config.CustomerCodeAPIOrigin, sc.Config.CustomerCodeMailKey, sc.Config.Environment == "development", sc.Logger)}
	marketService := markets.New(markets.Deps{Domains: siteService.MarketDomains, Read: siteService.MarketDirectory})
	directory := marketService.Directory
	themeDeps := themecache.Deps{
		DB: sc.DB, Logger: sc.Logger, AssetsBaseURL: sc.Config.AssetsBaseURL, PollInterval: sc.Config.PollInterval, Outage: sc.Outage,
	}
	if sc.Config.ThemeObjects.Primary() {
		themeDeps.ContentObjects = sc.ThemeObjects
	}
	themes := themecache.New(themeDeps)
	reader := commerceread.Reader{DB: sc.DB, CursorKey: sc.SealingKey, UGCHost: sc.Config.UGCHost}
	// publicHost resolves published store domains; readHost also resolves a theme
	// preview host (<token>.<PreviewDomain>), which shows the previewed store.
	publicHost := func(ctx context.Context, host string) (uuid.UUID, error) {
		site, err := siteService.Host(ctx, host)
		return site.StoreID, err
	}
	readHost := func(ctx context.Context, host string) (uuid.UUID, bool, error) {
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		host = strings.ToLower(host)
		if session, ok := sites.CurrentPreview(ctx); ok {
			return session.StoreID, true, nil
		}
		id, err := publicHost(ctx, host)
		return id, false, err
	}
	anyHost := func(ctx context.Context, host string) (uuid.UUID, error) {
		id, _, err := readHost(ctx, host)
		return id, err
	}
	// The cart and checkout know the signed-in shopper by the account session alone.
	customer := func(ctx context.Context, store uuid.UUID, session string) (cart.Customer, error) {
		who, err := consumer.Customer(ctx, store, session)
		if errors.Is(err, account.ErrSignedOut) {
			return cart.Customer{}, cart.ErrSignedOut
		}
		if err != nil || who == nil {
			return cart.Customer{}, err
		}
		return cart.Customer{ID: who.ID, Email: who.Email}, nil
	}
	carts := cart.New(cart.Deps{DB: sc.DB, Payments: sc.CheckoutPayments, Host: anyHost, Markets: directory, Customer: customer, Now: sc.Now, Logger: sc.Logger,
		Wishlist: func(ctx context.Context, store uuid.UUID, session string, add []int64, remove int64) (*storeapi.Wishlist, error) {
			list, err := consumer.Wishlist(ctx, store, session, add, remove)
			if errors.Is(err, account.ErrSignedOut) {
				return nil, cart.ErrSignedOut
			}
			return list, err
		},
	})
	placementService := placements.New(sc.DB, sc.Config.Environment == "development")
	pageService := pages.New(pages.Deps{
		AppExtensions:    placementService.Theme,
		Consumer:         consumer,
		Cart:             carts,
		CatalogReader:    reader,
		VerificationTags: siteService.VerificationTags,
		Generation:       siteService.Generation,
		CheckoutForm:     carts.Form,
		OrderPay: func(ctx context.Context, store uuid.UUID, sel markets.Selection, session, key, email string) (*storeapi.OrderPay, error) {
			who, err := customer(ctx, store, session)
			if err != nil && !errors.Is(err, cart.ErrSignedOut) {
				return nil, err
			}
			return carts.OrderPay(ctx, store, who, sel, 0, key, email)
		},
		Markets: directory,
		Fonts:   runtimeFonts(sc),
		Logger:  sc.Logger,
	})
	reviewKey := func(ctx context.Context, id uuid.UUID) ([]byte, error) {
		sealed, err := sqlc.New(sc.DB).ReviewCapabilityKey(ctx)
		if err != nil {
			return nil, err
		}
		return sc.SealingKey.Open(sealed)
	}
	formDeps := forms.Deps{Markets: directory, Host: publicHost, ReadHost: anyHost, DB: sc.DB, Customer: consumer.Customer, ConfirmationSender: sc.Marketing.ConfirmationSender}
	if sc.SealingKey != nil {
		formDeps.WithdrawalKey = []byte(sc.SealingKey.Encode())
	}
	m := &Modules{
		Placements: placementService,
		Support:    support.New(sc.DB, sc.Config.AssetsDir),
		Events:     events.New(events.Deps{VisitorHook: sc.Marketing.CustomerHook, DB: sc.DB, Logger: sc.Logger, Now: sc.Now}),
		Sites:      siteService,
		Forms:      forms.New(formDeps),
		Reviews: reviews.New(reviews.Deps{DB: sc.DB, ListPublic: reader.Reviews, Host: publicHost, ReadHost: readHost, Key: reviewKey, Now: sc.Now,
			Customer: func(ctx context.Context, store uuid.UUID, session string) (int64, error) {
				who, err := customer(ctx, store, session)
				return who.ID, err
			}}),
		Unsubscribe: unsubscribe.New(oneClickDeps(sc, reviewKey)),
		Cart:        carts,
		// The account API serves the store's own host only: editor previews run the
		// account center on sample data.
		Account: account.New(account.Deps{Native: consumer, CatalogReader: reader, Resolve: func(ctx context.Context, host, market, locale string) (uuid.UUID, markets.Selection, error) {
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
			site, err := siteService.Host(ctx, strings.ToLower(host))
			if err != nil {
				return uuid.Nil, markets.Selection{}, err
			}
			dir, err := directory(ctx, site.StoreID)
			if err != nil {
				return uuid.Nil, markets.Selection{}, err
			}
			sel, ok := markets.Find(dir, market, locale)
			if !ok {
				return uuid.Nil, markets.Selection{}, account.ErrMarket
			}
			return site.StoreID, sel, nil
		}}),
		CustomData: customdata.New(customdata.Deps{Projection: customdata.Projection{DB: sc.DB, CursorKey: sc.SealingKey, Now: sc.Now}, Host: anyHost}),
		Catalog:    catalog.New(catalog.Deps{Cart: carts, CatalogReader: reader, PublicHost: publicHost, Host: anyHost, Markets: directory}),
		Themes:     themes,
		Pages:      pageService,
		Sessions:   sessions.New(sessions.Deps{DB: sc.DB, Now: sc.Now, Logger: sc.Logger}),
		SEO:        seo.New(seo.Deps{CatalogSitemap: reader.Sitemap, Markets: directory, Generation: siteService.Generation}),
	}
	if sc.DB != nil && sc.SealingKey != nil && sc.Now != nil {
		proofs, err := challenge.New([]byte(sc.SealingKey.Encode()), sc.Now, challenge.PostgresReplayGuard(sc.DB))
		if err == nil {
			formDeps.Proofs = proofs
			m.Forms = forms.New(formDeps)
			m.Challenge = challengeroutes.New(proofs, sc.Config.Secure, func(ctx context.Context, host string) (uuid.UUID, error) {
				if name, _, err := net.SplitHostPort(host); err == nil {
					host = name
				}
				site, err := siteService.Host(ctx, strings.ToLower(host))
				return site.StoreID, err
			})
		}
	}
	return m
}

// assetsOrigin is the scheme and host of an absolute ASSETS_BASE_URL; "" for a
// path on the store's own host.
func assetsOrigin(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func paymentCapacity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimSuffix(r.URL.Path, "/")
		pay := r.Method == http.MethodPost && ((cartroutes.OrderCall(path) && path != "/api/storefront/v1/cart/recover") || path == "/api/storefront/v1/orders/pay/status")
		if pay || (r.Method == http.MethodGet && path == "/api/storefront/v1/checkout/status") {
			r = r.WithContext(publichttp.WithReservedSlot(r.Context()))
		} else if cartroutes.PreparationPath(path) {
			// The catch-all HTML handler must not inherit a reservation for an
			// unknown API suffix. Use chi’s registered method and route pattern.
			route := chi.RouteContext(r.Context())
			if route == nil || cartroutes.PreparationPath(route.Routes.Find(chi.NewRouteContext(), r.Method, path)) {
				r = r.WithContext(publichttp.WithCartSlot(r.Context()))
			}
		}
		next.ServeHTTP(w, r)
	})
}
func NewRouter(sc *svc.ServiceContext, m *Modules) chi.Router {
	router := chi.NewRouter()
	router.Use(chimiddleware.RequestID)
	router.Use(chimiddleware.Recoverer)
	// Outermost of the response writers: a response built from last known
	// values during a PostgreSQL outage leaves as no-store.
	router.Use(lastgood.Middleware)
	router.Use(sites.WithRequestCache)
	storefrontHandler := storefront.NewHandler(storefrontDeps(sc, m))
	router.Use(storefrontHandler.StripeReturnCleanup)
	router.Use(paymentCapacity)
	router.Use(platformhttp.RequestLog(sc.Logger))
	router.Use(storefront.PreviewOrders(sc.Config.PreviewDomain))
	// The storefront password (storefront-password.md) stands in front of every shopper route.
	router.Use(storefrontHandler.PasswordGate)
	router.Use(storefrontHandler.InvalidateSubscriberOnChange)
	if m.Challenge != nil {
		router.Use(m.Challenge.Middleware)
		m.Challenge.Register(router)
	}
	router.Handle("/media/*", storefrontmedia.Handler(sc.DB, sc.Config.AssetsDir, &sc.Config.PublicMedia))
	router.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("ok"))
	})
	brandShell := func(r *http.Request) *pages.BrandShell {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.ToLower(host)
		scheme := "http"
		if sc.Config.Secure {
			scheme = "https"
		}
		if session, ok := sites.CurrentPreview(r.Context()); ok {
			var err error
			version := session.PinnedVersion
			if session.Kind == "editor" {
				version, err = m.Sites.ThemeVersion(r.Context(), session.StoreID, session.ThemeID)
			}
			if err != nil || version < 1 {
				return nil
			}
			saved, err := m.Themes.Load(r.Context(), session.StoreID, session.ThemeID, version)
			if err != nil {
				return nil
			}
			var reader themeproto.Reader = saved
			if session.Kind == "editor" && len(session.Overlay) > 0 {
				reader = themeproto.OverlayReader{Base: saved, Files: session.Overlay}
			}
			shell, err := m.Pages.BrandShell(r.Context(), pages.Request{
				StoreID: session.StoreID, Origin: scheme + "://" + r.Host, Path: "/", Query: r.URL.Query(), Theme: reader, Fresh: true,
			})
			if err != nil {
				return nil
			}
			return shell
		}
		site, err := m.Sites.Host(r.Context(), host)
		if err != nil {
			return nil
		}
		live, err := m.Themes.Live(r.Context(), site.StoreID)
		if err != nil {
			return nil
		}
		shell, err := m.Pages.BrandShell(r.Context(), pages.Request{
			StoreID: site.StoreID, Origin: scheme + "://" + r.Host, Path: "/", Query: r.URL.Query(), Theme: live,
		})
		if err != nil {
			return nil
		}
		// A protected store opens these pages without the password: they show no policy titles
		// (storefront-password.md).
		if site.Password.Enabled {
			return shell.Protected()
		}
		return shell
	}
	placementroutes.Register(router, m.Placements, m.Sites)
	supportroutes.Discovery(router, m.Sites, sc.Config.AdminOrigin)
	supportroutes.Register(router, m.Support, m.Sites, sc.Config.Secure, sc.Config.ClientIPHeader, m.Account)
	formroutes.RegisterWithShell(router, m.Forms, sc.Logger, sc.Config.Secure, sc.Config.ClientIPHeader, brandShell)
	reviewroutes.RegisterWithShell(router, m.Reviews, sc.Logger, sc.Config.Secure, sc.Config.ClientIPHeader, brandShell)
	unsubscriberoutes.Register(router, m.Unsubscribe, sc.Logger)
	catalogroutes.Register(router, m.Catalog, sc.Logger, sc.Config.Secure)
	customdataroutes.Register(router, m.CustomData, sc.Logger)
	cartroutes.Register(router, m.Cart, sc.Logger, sc.Config.Secure, sc.Config.ClientIPHeader, false)
	accountroutes.Register(router, m.Account, sc.Logger, sc.Config.Secure, sc.Config.ClientIPHeader)
	storefrontHandler.Register(router)
	return router
}

func storefrontDeps(sc *svc.ServiceContext, m *Modules) storefront.Deps {
	deps := storefront.Deps{
		DirectProof: m.Challenge != nil, Logger: sc.Logger, Sites: m.Sites, Themes: m.Themes, Pages: m.Pages, SEO: m.SEO,
		ShopOrigin: sc.Config.ShopOrigin, PreviewDomain: sc.Config.PreviewDomain, AdminOrigin: sc.Config.AdminOrigin, Secure: sc.Config.Secure,
		Cart: m.Cart, CartCookies: cartroutes.Cookies{Secure: sc.Config.Secure, ClientIPHeader: sc.Config.ClientIPHeader},
		Events: m.Events, Sessions: m.Sessions, AssetsOrigin: assetsOrigin(sc.Config.AssetsBaseURL),
	}
	if m.Forms != nil && sc.DB != nil {
		deps.MarketingShopper = m.Forms.MarketingShopper
		deps.BrowserShopper = m.Forms.BrowserShopper
	}
	if os.Getenv("MERQA_HOST_PURGE_URL") != "" {
		deps.PurgeBacklog = func(ctx context.Context) (bool, error) { return cachepolicy.Backlog(ctx, sc.DB) }
	}
	if sc.SealingKey != nil {
		deps.CartCookies.PreviewKey = []byte(sc.SealingKey.Encode())
	}
	if sc.Config.AssetsDir != "" {
		deps.Assets = &assetstore.Dir{Root: sc.Config.AssetsDir}
	}
	return deps
}

func Run(ctx context.Context) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	app, err := NewApp(ctx, "")
	if err != nil {
		return err
	}
	defer app.Close()
	return platformhttp.ServeGrace(ctx, app.Server, app.ServiceContext.Logger, app.Server.WriteTimeout)
}

type App struct {
	Server         *http.Server
	ServiceContext *svc.ServiceContext
	Close          func()
	modules        *Modules
}

func (a *App) ReviewMedia(private assetstore.R2) http.Handler {
	return reviews.UGCDownload{Host: a.ServiceContext.Config.UGCHost, Private: private, Lookup: (reviews.Projection{DB: a.ServiceContext.DB}).DownloadObject}
}

// SetReviewIntake connects the store's buyer review intake (the API of the same process), so a
// buyer's review can carry photos and video. Call it before the server takes requests.
func (a *App) SetReviewIntake(intake reviewmodel.BuyerIntake) { a.modules.Reviews.SetIntake(intake) }

func NewApp(ctx context.Context, ugcHost string, marketing ...svc.Marketing) (*App, error) {
	config, err := svc.NewConfig()
	if err != nil {
		return nil, err
	}
	config.UGCHost = ugcHost
	ctx, capacity, stopWorkers, err := renderContext(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancelWorkers := context.WithCancel(ctx)
	sc, err := svc.NewServiceContext(ctx, config)
	if err != nil {
		cancelWorkers()
		stopWorkers()
		return nil, err
	}
	sc.Logger.Info("render workers", "concurrency", capacity.Concurrency, "queue", capacity.Queue, "queue_time", capacity.QueueTime.String(), "kept", capacity.Idle, "worker_mib", capacity.WorkerBytes>>20, "pool_mib", capacity.PoolBytes>>20)
	var workers sync.WaitGroup
	if len(marketing) != 0 {
		sc.Marketing = marketing[0]
	}
	modules := NewModules(sc)
	// notifications.md "One-click unsubscribe": the Storefront keeps serving without Jobs' keys and answers
	// one-click POSTs 503 and /healthz/oneclick 503 until they are right. Jobs publishes them on its first sweep,
	// after this Storefront is built: a start waits for them, and says so only when they do not come.
	if sc.DB != nil {
		workers.Go(func() { modules.Unsubscribe.Await(ctx, sc.Logger, 5*time.Second, unsubscribe.KeyWait) })
	}
	workers.Go(func() { modules.Themes.Watch(ctx) })
	workers.Go(func() { modules.Sessions.Run(ctx) })
	// Off unless DEBUG_ADDR names a loopback address (services/storefront/README.md "Profiling").
	workers.Go(func() {
		if err := platformhttp.ServeDebug(ctx, os.Getenv("DEBUG_ADDR"), sc.Logger); err != nil {
			sc.Logger.ErrorContext(ctx, "profiler not served", "error", err)
		}
	})
	server := platformhttp.NewServer(config.Address, NewRouter(sc, modules))
	server.WriteTimeout = max(config.CheckoutTimeout, 120*time.Second) + 10*time.Second
	server.BaseContext = func(net.Listener) context.Context { return context.WithoutCancel(ctx) }
	return &App{Server: server, ServiceContext: sc, modules: modules, Close: func() {
		cancelWorkers()
		workers.Wait()
		// The server takes no more beacons: write what is left.
		flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if flushErr := modules.Sessions.Flush(flushCtx); flushErr != nil {
			sc.Logger.ErrorContext(flushCtx, "session counts lost at shutdown", "error", flushErr)
		}
		stopWorkers()
		sc.Close()
	}}, nil
}

func runtimeFonts(sc *svc.ServiceContext) func(context.Context, uuid.UUID, []string) (map[string]themefonts.FontFamily, error) {
	return fonts.New(fonts.Deps{Queries: sqlc.New(sc.DB), AssetsBaseURL: sc.Config.AssetsBaseURL, Outage: sc.Outage}).Library
}

// oneClickDeps wires one-click unsubscribes (notifications.md "One-click unsubscribe") to the database. A
// regional instance has none: it records nothing and answers 503 (Edge never sends it one-click requests).
func oneClickDeps(sc *svc.ServiceContext, reviewKey func(context.Context, uuid.UUID) ([]byte, error)) unsubscribe.Deps {
	return unsubscribe.Deps{
		// A store that never set up reviews sent no review email: nothing to record, like an unknown host.
		ReviewKey: func(ctx context.Context, id uuid.UUID) ([]byte, error) {
			key, err := reviewKey(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, unsubscribe.ErrUnknownHost
			}
			return key, err
		},
		// Any domain of the store with a verified connection, paused or not: Edge sends every one-click
		// request to the central origin (edge.md "One-click unsubscribe"), which reads the database. A
		// regional instance has no database and records nothing (503).
		Store: func(ctx context.Context, host string) (uuid.UUID, error) {
			if sc.DB == nil {
				return uuid.Nil, unsubscribe.ErrUnavailable
			}
			id, err := sqlc.New(sc.DB).UnsubscribeStoreByHost(ctx, host)
			if errors.Is(err, pgx.ErrNoRows) {
				return uuid.Nil, unsubscribe.ErrUnknownHost
			}
			return id, err
		},
		Now: sc.Now,
		// Jobs' sealing public keys (notifications.md "One-click unsubscribe"); a regional instance has no
		// database and records nothing (503).
		Directory: func(ctx context.Context) (unsubscribe.Directory, error) {
			if sc.DB == nil {
				return unsubscribe.Directory{}, unsubscribe.ErrUnavailable
			}
			keys, err := sqlc.New(sc.DB).SealingKeyDirectory(ctx)
			if errors.Is(err, pgx.ErrNoRows) {
				return unsubscribe.Directory{}, fmt.Errorf("%w: Jobs has published no sealing key", unsubscribe.ErrUnavailable)
			}
			if err != nil {
				return unsubscribe.Directory{}, err
			}
			var dir unsubscribe.Directory
			for i := 0; i+32 <= len(keys); i += 32 {
				// An all-zero key is never a key (sealedbox.ParsePublicKey refuses it too).
				if key := sealedbox.PublicKey(keys[i : i+32]); key != (sealedbox.PublicKey{}) {
					dir.Jobs = append(dir.Jobs, key)
				}
			}
			return dir, nil
		},
		Record: func(ctx context.Context, store uuid.UUID, tokenHash, sealed []byte, limit int) (unsubscribe.Recording, error) {
			const kind = "reviews"
			if sc.DB == nil {
				return unsubscribe.Recording{}, unsubscribe.ErrUnavailable
			}
			// Presence first (one index probe for every repeat), a count bounded by the cap only when an insert is
			// needed, then the insert; a concurrent click's row makes the insert a no-op and is the answer.
			q := sqlc.New(sc.DB)
			recorded, err := q.OneClickRecorded(ctx, sqlc.OneClickRecordedParams{Kind: kind, TokenHash: tokenHash})
			if err != nil || recorded {
				return unsubscribe.Recording{Present: recorded}, err
			}
			pending, err := q.OneClickPending(ctx, int32(limit))
			if err != nil || int(pending) >= limit {
				return unsubscribe.Recording{Pending: int(pending)}, err
			}
			n, err := q.RecordOneClickUnsubscribe(ctx, sqlc.RecordOneClickUnsubscribeParams{Kind: kind, TokenHash: tokenHash, Sealed: sealed})
			return unsubscribe.Recording{Inserted: n == 1, Present: err == nil && n == 0, Pending: int(pending)}, err
		},
	}
}
