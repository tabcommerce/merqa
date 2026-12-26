package routes

import (
	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/routes/account"
	"tabcommerce.io/api/internal/http/routes/activity"
	analyticsroutes "tabcommerce.io/api/internal/http/routes/analytics"
	"tabcommerce.io/api/internal/http/routes/commerce"
	"tabcommerce.io/api/internal/http/routes/content"
	"tabcommerce.io/api/internal/http/routes/customdata"
	"tabcommerce.io/api/internal/http/routes/customerevents"
	"tabcommerce.io/api/internal/http/routes/customers"
	"tabcommerce.io/api/internal/http/routes/developer"
	"tabcommerce.io/api/internal/http/routes/discounts"
	"tabcommerce.io/api/internal/http/routes/editor"
	"tabcommerce.io/api/internal/http/routes/externalapps"
	"tabcommerce.io/api/internal/http/routes/feeds"
	"tabcommerce.io/api/internal/http/routes/fonts"
	"tabcommerce.io/api/internal/http/routes/forms"
	"tabcommerce.io/api/internal/http/routes/health"
	"tabcommerce.io/api/internal/http/routes/imports"
	"tabcommerce.io/api/internal/http/routes/integrations"
	"tabcommerce.io/api/internal/http/routes/inventoryops"
	"tabcommerce.io/api/internal/http/routes/markets"
	"tabcommerce.io/api/internal/http/routes/notifications"
	"tabcommerce.io/api/internal/http/routes/orders"
	ledgerhttp "tabcommerce.io/api/internal/http/routes/paymentledger"
	"tabcommerce.io/api/internal/http/routes/products"
	"tabcommerce.io/api/internal/http/routes/purchases"
	"tabcommerce.io/api/internal/http/routes/recovery"
	"tabcommerce.io/api/internal/http/routes/resources"
	"tabcommerce.io/api/internal/http/routes/reviews"
	"tabcommerce.io/api/internal/http/routes/shipping"
	"tabcommerce.io/api/internal/http/routes/siteverification"
	"tabcommerce.io/api/internal/http/routes/storefronturls"
	"tabcommerce.io/api/internal/http/routes/stores"
	"tabcommerce.io/api/internal/http/routes/support"
	"tabcommerce.io/api/internal/http/routes/themedata"
	"tabcommerce.io/api/internal/http/routes/themes"
	"tabcommerce.io/api/internal/modules"
	formmodule "tabcommerce.io/api/internal/modules/forms"
	"tabcommerce.io/api/internal/modules/paymentledger"
	purchasemodule "tabcommerce.io/api/internal/modules/purchases"
	shippingmodule "tabcommerce.io/api/internal/modules/shipping"
	thememodule "tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/domain/placements"
	supportmodule "tabcommerce.io/domain/support"
)

// Registry holds one handler per route family.
type Extension interface{ Register(huma.API) }

type Registry struct {
	PaymentReceipts  paymentledger.ReceiptReader
	PaymentRefunds   *paymentledger.AdminClient
	EnrollmentSource ledgerhttp.EnrollmentSource
	EnrollmentAccess identity.Resolver
	Feeds            feeds.Handler
	InventoryOps     *inventoryops.Handler
	Recovery         *recovery.Handler
	Integrations     *integrations.Handler
	ExternalApps     *externalapps.Handler
	Placements       *placements.Service
	ThemeData        *themedata.Handler
	Developer        *developer.Handler
	Extensions       []Extension
	SiteVerification *siteverification.Handler
	Imports          *imports.Handler
	Purchases        *purchases.Handler
	Forms            *forms.Handler
	Support          *support.Handler
	Reviews          *reviews.Handler
	CustomerEvents   *customerevents.Handler
	CustomData       *customdata.Handler
	StorefrontURLs   *storefronturls.Handler
	Commerce         *commerce.Handler
	Notifications    *notifications.Handler
	Shipping         *shipping.Handler
	Markets          *markets.Handler
	Content          *content.Handler
	Health           *health.Handler
	Account          *account.Handler
	Stores           *stores.Handler
	Products         *products.Handler
	Orders           *orders.Handler
	Customers        *customers.Handler
	Discounts        *discounts.Handler
	Activity         *activity.Handler
	Themes           *themes.Handler
	Editor           *editor.Handler
	Resources        *resources.Handler
	Analytics        *analyticsroutes.Handler
	Fonts            *fonts.Handler
}

func NewRegistry(svcCtx *svc.ServiceContext, services *modules.Services, extensions ...Extension) *Registry {
	return &Registry{
		PaymentReceipts:  paymentledger.ReceiptReader{DB: svcCtx.DB},
		PaymentRefunds:   svcCtx.Config.PaymentRefunds,
		EnrollmentSource: services.Stores.PaymentEnrollmentSource,
		EnrollmentAccess: services.Accounts.Resolve,
		Feeds:            feeds.Handler{Service: services.Feeds},
		ExternalApps:     externalapps.NewHandler(services.ExternalApps),
		Placements:       placements.New(svcCtx.DB, svcCtx.Config.Environment == "development").WithThemeChange(thememodule.RecordAppSettings),
		Integrations:     integrations.NewHandler(services.Integrations),
		InventoryOps:     inventoryops.NewHandler(services.InventoryOps),
		Recovery:         recovery.NewHandler(services.Recovery),
		Extensions:       extensions,
		Developer:        developer.NewHandler(services.Developer, services.Themes, services.Editor).WithClientIP(svcCtx.Config.ClientIP).WithStorefront(services.Stores.LiveStorefrontURL).WithFeatureCheck(services.FeatureCheck),
		ThemeData:        themedata.NewHandler(services.Developer, services.ThemeData),
		SiteVerification: siteverification.NewHandler(services.SiteVerification),
		Imports:          imports.NewHandler(services.Imports),
		Purchases:        purchases.NewHandler(purchasemodule.New(svcCtx.DB).WithReadiness(svcCtx.SealingKey, svcCtx.Config.PaymentRefunds.PurchaseCapability)),
		Support:          support.NewHandler(supportmodule.New(svcCtx.DB, svcCtx.Config.AssetsDir)),
		Forms:            forms.NewHandler(formmodule.New(svcCtx.DB)), Reviews: reviews.NewHandler(services.Reviews),
		CustomerEvents: customerevents.NewHandler(services.CustomerEvents),
		CustomData:     customdata.NewHandler(services.CustomData).WithDeveloper(services.Developer),
		Content:        content.NewHandler(services.Content),
		Commerce:       commerce.NewHandler(services.Commerce),
		Notifications:  notifications.NewHandler(services.Notifications),
		Shipping:       shipping.NewHandler(services.Shipping).WithLabels(shippingmodule.NewLabelService(svcCtx.DB, svcCtx.SealingKey)),
		Markets:        markets.NewHandler(services.Markets),
		StorefrontURLs: storefronturls.NewHandler(services.StorefrontURLs),
		Health:         health.NewHandler(health.Deps{Ping: svcCtx.DB.Ping}),
		Account:        account.NewHandler(services.Accounts, svcCtx.Config.SecureCookies).WithClientIP(svcCtx.Config.ClientIP),
		Stores:         stores.NewHandler(services.Stores).WithLogger(svcCtx.Logger).WithPrivacy(services.StoreArchives, services.StoreErasures),
		Products:       products.NewHandler(services.Products),
		Orders:         orders.NewHandler(services.Orders).WithCustomerIDs(services.Customers.ID).WithMail(services.Notifications),
		Customers:      customers.NewHandler(services.Customers),
		Discounts:      discounts.NewHandler(services.Discounts),
		Activity:       activity.NewHandler(services.Audit),
		Themes:         themes.NewHandler(services.Themes).WithFeatureCheck(services.FeatureCheck),
		Editor:         editor.NewHandler(services.Editor),
		Resources:      resources.NewHandler(services.Resources).WithDeveloper(services.Developer),
		Analytics:      analyticsroutes.NewHandler(services.Analytics, svcCtx.Config.SecureCookies),
		Fonts:          fonts.NewHandler(services.Fonts, services.Developer),
	}
}

// NewDocumentationRegistry registers every route without live dependencies,
// for OpenAPI export.
func NewDocumentationRegistry(extensions ...Extension) *Registry {
	return &Registry{
		ExternalApps:     externalapps.NewHandler(nil),
		Integrations:     integrations.NewHandler(nil),
		InventoryOps:     inventoryops.NewHandler(nil),
		Recovery:         recovery.NewHandler(nil),
		Extensions:       extensions,
		Developer:        developer.NewHandler(nil, nil, nil),
		ThemeData:        themedata.NewHandler(nil, nil),
		SiteVerification: siteverification.NewHandler(nil),
		Imports:          imports.NewHandler(nil),
		Purchases:        purchases.NewHandler(nil),
		Support:          support.NewHandler(nil),
		Forms:            forms.NewHandler(nil), Reviews: reviews.NewHandler(nil),
		CustomerEvents: customerevents.NewHandler(nil),
		CustomData:     customdata.NewHandler(nil).WithDeveloper(nil),
		Content:        content.NewHandler(nil),
		Commerce:       commerce.NewHandler(nil),
		Notifications:  notifications.NewHandler(nil),
		Shipping:       shipping.NewHandler(nil),
		Markets:        markets.NewHandler(nil),
		StorefrontURLs: storefronturls.NewHandler(nil),
		Health:         health.NewHandler(health.Deps{}),
		Account:        account.NewHandler(nil, false),
		Stores:         stores.NewHandler(nil),
		Products:       products.NewHandler(nil),
		Orders:         orders.NewHandler(nil),
		Customers:      customers.NewHandler(nil),
		Discounts:      discounts.NewHandler(nil),
		Activity:       activity.NewHandler(nil),
		Themes:         themes.NewHandler(nil),
		Editor:         editor.NewHandler(nil),
		Resources:      resources.NewHandler(nil).WithDeveloper(nil),
		Analytics:      analyticsroutes.NewHandler(nil),
		Fonts:          fonts.NewHandler(nil, nil),
	}
}

func (r *Registry) middleware(api huma.API) {
	// Default deny: an operation needs a session and a store unless
	// operationAccess exempts it. Installed first, so it runs before edition
	// middleware and every handler.
	api.UseMiddleware(requireIdentity)
	api.UseMiddleware(r.Activity.SupportChanges)
	// Install edition middleware before any operation, independently of extension order.
	for _, extension := range r.Extensions {
		if before, ok := extension.(interface{ BeforeRegister(huma.API) }); ok {
			before.BeforeRegister(api)
		}
	}
}

// Group shares one Huma registry for a set of top-level /api/v1 paths.
// The group without roots owns all remaining paths, including extensions.
type Group struct {
	Roots    []string
	register func(huma.API)
}

func (r *Registry) Groups() []Group {
	// Content precedes Stores to keep Huma’s anonymous schema names stable.
	return []Group{
		{[]string{"content", "blog", "menus", "files", "media-settings"}, r.Content.Register},
		{[]string{"account", "instance", "store", "stores", "system-updates"}, func(api huma.API) {
			r.Account.Register(api)
			r.Stores.Register(api)
		}},
		{[]string{"products", "product-tags", "inventory", "inventory-operations"}, func(api huma.API) {
			r.Products.Register(api)
			r.InventoryOps.Register(api)
		}},
		{[]string{"orders", "shipping", "shipping-labels", "customers"}, func(api huma.API) {
			r.Orders.Register(api)
			r.Shipping.Register(api)
			r.Customers.Register(api)
		}},
		{[]string{"developer", "resources", "fonts", "media", "custom-data", "metafield-definitions", "metafields", "metaobject-definitions", "metaobjects"}, func(api huma.API) {
			r.Developer.Register(api)
			r.ThemeData.Register(api)
			r.CustomData.Register(api)
			r.Resources.Register(api)
			r.Fonts.Register(api)
		}},
		{[]string{"feeds", "integrations", "integration-requests", "integration-catalog", "external-apps", "site-verification", "imports", "customer-events"}, func(api huma.API) {
			r.Feeds.Register(api)
			r.ExternalApps.Register(api)
			r.ExternalApps.RegisterLaunch(api)
			externalapps.RegisterPlacements(api, r.Placements)
			r.Integrations.Register(api)
			r.SiteVerification.Register(api)
			r.Imports.Register(api)
			r.CustomerEvents.Register(api)
		}},
		{[]string{"purchases", "support", "forms", "reviews", "notifications", "recoveries", "discounts", "discount-rules"}, func(api huma.API) {
			r.Recovery.Register(api)
			r.Purchases.Register(api)
			r.Forms.Register(api)
			r.Support.Register(api)
			r.Reviews.Register(api)
			r.Notifications.Register(api)
			r.Discounts.Register(api)
		}},
		{[]string{"payment-receipts", "payment-enrollments", "payment-reconciliation"}, func(api huma.API) {
			ledgerhttp.RegisterReceiptReads(api, r.PaymentReceipts, r.PaymentRefunds)
			ledgerhttp.RegisterAdmin(api, r.PaymentRefunds)
			ledgerhttp.RegisterEnrollmentList(api, r.PaymentReceipts)
			ledgerhttp.RegisterEnrollment(api, r.PaymentRefunds, r.EnrollmentSource)
			ledgerhttp.RegisterEnrollmentReturn(api, r.PaymentRefunds, r.EnrollmentSource, r.EnrollmentAccess)
		}},
		{nil, r.registerRemaining},
	}
}

// RegisterGroup applies the same default-deny and team middleware to every group.
func (r *Registry) RegisterGroup(api huma.API, g Group) {
	r.middleware(api)
	g.register(api)
}

// Register builds the complete API for development, tests and offline export.
func (r *Registry) Register(api huma.API) {
	r.middleware(api)
	for _, g := range r.Groups() {
		g.register(api)
	}
}

func (r *Registry) registerRemaining(api huma.API) {
	for _, extension := range r.Extensions {
		extension.Register(api)
	}
	r.Commerce.Register(api)
	r.Markets.Register(api)
	r.StorefrontURLs.Register(api)
	r.Health.Register(api)
	r.Activity.Register(api)
	r.Themes.Register(api)
	r.Editor.Register(api)
	r.Analytics.Register(api)
}
