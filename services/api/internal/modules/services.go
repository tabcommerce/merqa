// Package modules lists the business modules one API process runs.
package modules

import (
	"context"
	"net/http"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/integrations/meta"
	"tabcommerce.io/api/internal/integrations/resend"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/analytics"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/commerce"
	"tabcommerce.io/api/internal/modules/commercepreview"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/api/internal/modules/customerevents"
	"tabcommerce.io/api/internal/modules/customers"
	"tabcommerce.io/api/internal/modules/developer"
	"tabcommerce.io/api/internal/modules/discounts"
	"tabcommerce.io/api/internal/modules/editor"
	"tabcommerce.io/api/internal/modules/externalapps"
	"tabcommerce.io/api/internal/modules/feeds"
	"tabcommerce.io/api/internal/modules/fonts"
	"tabcommerce.io/api/internal/modules/imports"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/inventoryops"
	"tabcommerce.io/api/internal/modules/markets"
	"tabcommerce.io/api/internal/modules/media"
	"tabcommerce.io/api/internal/modules/notifications"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/api/internal/modules/recovery"
	"tabcommerce.io/api/internal/modules/resources"
	"tabcommerce.io/api/internal/modules/reviews"
	"tabcommerce.io/api/internal/modules/runtime"
	"tabcommerce.io/api/internal/modules/shipping"
	"tabcommerce.io/api/internal/modules/siteverification"
	"tabcommerce.io/api/internal/modules/storefronturls"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/modules/subscriptions"
	"tabcommerce.io/api/internal/modules/themecatalog"
	"tabcommerce.io/api/internal/modules/themedata"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/publichttp"
)

type Services struct {
	// SeatLimit is Options.SeatLimit for edition routes (team invitations).
	SeatLimit func(context.Context, uuid.UUID) (int64, bool, error)
	// FeatureCheck and Entitlements are Options' (cloud plan features); nil allows every feature.
	FeatureCheck func(context.Context, uuid.UUID, string) error
	// LimitCheck is Options.LimitCheck (cloud plan limits); nil allows any count.
	LimitCheck       func(context.Context, uuid.UUID, string, int64) error
	Entitlements     func(context.Context, uuid.UUID) (any, error)
	InventoryOps     *inventoryops.Service
	Recovery         *recovery.Service
	Subscriptions    *subscriptions.Service
	Integrations     *integrations.Service
	ExternalApps     *externalapps.Service
	ThemeData        *themedata.Service
	Developer        *developer.Service
	Feeds            *feeds.Service
	SiteVerification *siteverification.Service
	CustomerEvents   *customerevents.Service
	CustomData       *customdata.Service
	StorefrontURLs   *storefronturls.Service
	Commerce         *commerce.Service
	Notifications    *notifications.Service
	Shipping         *shipping.Service
	Markets          *markets.Service
	Reviews          *reviews.Service
	Imports          *imports.Service
	Content          *content.Service
	Audit            *audit.Log
	Products         *products.Service
	Orders           *orders.Service
	Customers        *customers.Service
	Discounts        *discounts.Service
	Accounts         *accounts.Service
	Stores           *stores.Service
	Themes           *themes.Service
	Editor           *editor.Service
	Resources        *resources.Service
	Analytics        *analytics.Service
	Fonts            *fonts.Service
	// Media is the merchant media library; the Admin host serves its local-volume files (Library.AdminFiles).
	Media *media.Library

	// StoreArchives and StoreErasures are the owner's persistent exit archive and erasure requests
	// (merchant-admin.md "Store exit archive", "Personal data erasure").
	StoreArchives stores.Archives
	StoreErasures stores.Erasures
}

// New wires each module with its own Deps from the process resources.
type Options struct {
	CustomDataUsage customdata.UsageAdmission
	// MarketPolicy replaces the core market save rules (EE: the full payload,
	// domains and plan limits); nil keeps markets.Basic.
	MarketPolicy    func(markets.PolicyDeps) markets.Policy
	MarketDiscounts bool
	// ThemeMarketOverrides lets merchants write theme market override files
	// (packages/contracts/theme-market-overrides.md "Editions").
	ThemeMarketOverrides bool
	DeveloperMember      developer.MemberResolver
	ConnectionGuard      stores.ConnectionGuard
	ProbeTransport       func(http.RoundTripper) http.RoundTripper
	ExitGuard            stores.ExitGuard
	ExitOriginGuard      stores.ConnectionGuard
	PasswordSubscription func(context.Context, uuid.UUID) (bool, error)
	MediaHosting         func(context.Context, uuid.UUID) (content.MediaHosting, error)
	MediaUsage           func(context.Context, uuid.UUID) (int64, int64, error)
	// SeatLimit is the store's plan staff limit (cloud billing); nil is unlimited.
	SeatLimit func(context.Context, uuid.UUID) (int64, bool, error)
	// FeatureCheck answers nil when the store's plan includes a feature, else an
	// HTTP error (402 feature_required, billing.md "Plan features"); nil allows all.
	FeatureCheck func(context.Context, uuid.UUID, string) error
	// LimitCheck answers nil when the store may hold a count of a metric, else
	// an HTTP error (402 limit_reached); nil allows any count.
	LimitCheck func(context.Context, uuid.UUID, string, int64) error
	// Entitlements reads the store's features fresh (cloud billing's view).
	Entitlements                 func(context.Context, uuid.UUID) (any, error)
	IncludeServicePauses         bool
	OpenRegistration, MultiStore bool
	ResolveMember                accounts.MemberResolver
	// Invited admits the holder of a pending team invitation to sign up.
	Invited      func(ctx context.Context, email, token string) (bool, error)
	MemberStores stores.MemberStores
	// HostedMail replaces the environment's account mailer (cloud: the ops
	// console's platform email account, ops-console.md "Platform email").
	HostedMail accounts.HostedAccountMail
}

func New(sc *svc.ServiceContext, options ...Options) *Services {
	policy := Options{}
	if len(options) > 0 {
		policy = options[0]
	}
	var primary, mirror *assetstore.ThemeObjects
	if sc.Config.ThemeObjects.Primary() {
		primary = sc.ThemeObjects
	}
	if sc.Config.ThemeObjects.Mirror() {
		mirror = sc.ThemeObjects
	}
	apps := externalapps.New(sc.DB, sc.Config.AdminOrigin, sc.Now).WithDirectory(sc.Config.AppDirectoryURL).WithSealing(sc.SealingKey)
	snapshots := assetstore.SnapshotObjects(sc.ThemeObjects, sc.Config.AssetsDir)
	themeService := themes.New(themes.Deps{Catalog: themecatalog.New(apps.ThemeDirectory), DevelopmentEnabled: sc.Config.ThemeDevelopmentEnabled, DB: sc.DB, Assets: sc.Assets, ContentObjects: primary, MirrorObjects: mirror, CatalogEnabled: sc.Config.CatalogEnabled, SnapshotObjects: snapshots, SnapshotsEnabled: snapshots != nil && sc.Config.ThemeSnapshots, MarketOverrides: policy.ThemeMarketOverrides})
	storeService := stores.New(stores.Deps{ExitGuard: policy.ExitGuard, ExitOriginGuard: policy.ExitOriginGuard, PasswordSubscription: policy.PasswordSubscription, IncludeServicePauses: policy.IncludeServicePauses, MemberStores: policy.MemberStores,
		DB: sc.DB, AdminKey: sc.SealingKey,
		Origin: sc.StorefrontOrigin, PrepareThemeExport: func(ctx context.Context, id uuid.UUID) (stores.ThemeArchive, error) {
			return themeService.PrepareExport(ctx, id)
		},
		InstallTheme: func(ctx context.Context, storeID uuid.UUID) error {
			_, err := themeService.EnsureStarter(ctx, storeID)
			return err
		},
	})
	// Without the private exit bucket the archive routes answer 503; a nil interface, not a zero R2.
	storeArchives := stores.Archives{DB: sc.DB}
	if sc.Config.ExitObjects.Bucket != "" {
		storeArchives.Objects = sc.Config.ExitObjects
	}
	auditLog := audit.New(audit.Deps{DB: sc.DB, Logger: sc.Logger})
	editorDeps := editor.Deps{
		DB: sc.DB, Documents: themeService.Documents, PreviewOrigin: sc.Config.PreviewOrigin, Now: sc.Now,
		MarketOverrides: policy.ThemeMarketOverrides,
	}
	samples := &commercepreview.Service{DB: sc.DB}
	editorDeps.AcquireSample = func(ctx context.Context, store, theme, revision, session uuid.UUID) error {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		refs, err := themeService.PreviewRefs(ctx, store, theme, revision)
		if err != nil {
			return err
		}
		_, err = samples.Open(ctx, store, session, refs)
		return err
	}
	if sc.Config.ObjectOverlays || primary != nil {
		editorDeps.OverlayObjects = sc.ThemeObjects
	}
	editorService := editor.New(editorDeps)
	var marketPolicy markets.Policy
	if policy.MarketPolicy != nil {
		marketPolicy = policy.MarketPolicy(markets.PolicyDeps{DB: sc.DB, Limits: policy.LimitCheck})
	}
	// The runtime copy carries the store's shipping options and markets; both modules deliver it.
	runtimeService := runtime.New(runtime.Deps{DB: sc.DB, Logger: sc.Logger})
	accountService := accounts.New(accounts.Deps{HostedMail: policy.HostedMail, Mail: accountMail(sc), Logger: sc.Logger, ResolveMember: policy.ResolveMember, Invited: policy.Invited, OpenRegistration: policy.OpenRegistration, MultiStore: policy.MultiStore, SetupToken: sc.Config.SetupToken, AdminOrigin: sc.Config.AdminOrigin, DB: sc.DB, Now: sc.Now})
	library := &media.Library{ResolveThemeImages: themeService.ResolvePendingImages, DB: sc.DB, Key: sc.SealingKey, Root: filepath.Join(sc.Config.AssetsDir, "media"), PublicBase: sc.Config.Media.PublicBase}
	if objects := sc.Config.Media.PublicObjects; objects.Bucket != "" {
		objects.Now = sc.Now
		library.Objects = &objects
	}

	var ledger orders.PaymentLedger
	if sc.Config.PaymentRefunds != nil {
		ledger = orderRefundLedger{paymentledger.ReceiptReader{DB: sc.DB}, sc.Config.PaymentRefunds}
	}
	return &Services{
		SeatLimit:        policy.SeatLimit,
		FeatureCheck:     policy.FeatureCheck,
		LimitCheck:       policy.LimitCheck,
		Entitlements:     policy.Entitlements,
		InventoryOps:     inventoryops.New(inventoryops.Deps{DB: sc.DB, Record: auditLog.Record}),
		Recovery:         recovery.New(recovery.Deps{StorefrontURL: storeService.LiveStorefrontURL, Record: auditLog.Record}),
		Subscriptions:    subscriptions.New(sc.DB),
		ExternalApps:     apps,
		Integrations:     integrations.New(integrations.Deps{Sealing: sc.SealingKey, DB: sc.DB, Now: sc.Now, Logger: sc.Logger, Audit: auditLog}),
		ThemeData:        themedata.New(themedata.Deps{DB: sc.DB, Markets: runtimeService.Directory}),
		Developer:        developer.New(developer.Deps{DB: sc.DB, Now: sc.Now, ResolveMember: policy.DeveloperMember}),
		Feeds:            &feeds.Service{DB: sc.DB, Q: sqlc.New(sc.DB), Key: sc.SealingKey, Objects: assetstore.FeedObjects(sc.ThemeObjects, sc.Config.AssetsDir), Origin: sc.Config.FeedsPublicOrigin, SharedHost: sc.Config.FeedsShareHost, MultiMarket: policy.ThemeMarketOverrides},
		SiteVerification: siteverification.New(sc.DB),
		CustomerEvents:   customerevents.New(customerevents.Deps{DB: sc.DB, Key: sc.SealingKey, Meta: &meta.Client{Version: sc.Config.MetaGraphVersion}}),
		CustomData: customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: sc.DB, Usage: policy.CustomDataUsage, CursorRoot: sc.KeyRoot(), ProductFieldsChanged: content.ProductFieldsChanged}, Audit: auditLog, Preview: func(ctx context.Context, store, theme uuid.UUID, id, kind string) (customdata.PreviewResult, error) {
			p, err := editorService.CreateObjectPreviewKind(ctx, store, theme, id, kind)
			return customdata.PreviewResult{ID: p.ID, Kind: p.Kind, ThemeID: p.ThemeID, Origin: p.Origin, Sequence: p.Sequence, RevisionID: p.RevisionID, URL: p.URL, ExpiresAt: p.ExpiresAt}, err
		}}),
		Content:        content.New(content.Deps{DB: sc.DB, Library: library, Audit: auditLog}),
		StorefrontURLs: storefronturls.New(storefronturls.Deps{Record: auditLog.Record, Editor: storefronturls.RedirectEditor{DB: sc.DB}}),
		Notifications:  notifications.New(notifications.Deps{DB: sc.DB, Key: sc.SealingKey, Sender: &email.Client{HTTP: &http.Client{Timeout: 30 * time.Second}}}),
		Commerce: commerce.New(commerce.Deps{DB: sc.DB, Record: auditLog.Record, Rename: func(ctx context.Context, store uuid.UUID, name string) error {
			_, err := storeService.Rename(ctx, store, name)
			return err
		}}),

		Shipping: shipping.New(shipping.Deps{DB: sc.DB, Runtime: runtimeService, Record: auditLog.Record, Logger: sc.Logger}),
		Markets:  markets.New(markets.Deps{PrimaryOnly: marketPolicy == nil, TranslationReadiness: themeService.TranslationReadiness, DB: sc.DB, Audit: auditLog, Runtime: runtimeService, Logger: sc.Logger, Policy: marketPolicy}),
		Imports: imports.New(imports.Deps{AdminOrigin: sc.Config.AdminOrigin, ImportMedia: library.Import, Audit: auditLog, DB: sc.DB, PrimaryOrigin: storeService.LiveStorefrontURL, PrimaryOnly: marketPolicy == nil,
			Sealing: sc.SealingKey, Now: sc.Now, PrivateSources: sc.Config.Environment == "development",
			SourceHTTP: publichttp.NewMerchantClientWith(publichttp.MerchantOptions{Timeout: 15 * time.Second, AllowPrivate: sc.Config.Environment == "development", PerHost: 2})}),
		Reviews:   reviews.New(reviews.Deps{Audit: auditLog, DB: sc.DB, Key: sc.SealingKey, StorefrontKey: sc.StorefrontPublicKey, Now: sc.Now, IncludeServicePauses: policy.IncludeServicePauses, PrivateMedia: sc.Config.ReviewObjects, Sender: &email.Client{HTTP: &http.Client{Timeout: 30 * time.Second}}}),
		Audit:     auditLog,
		Products:  products.New(products.Deps{DB: sc.DB, Logger: sc.Logger, Audit: auditLog}),
		Orders:    orders.New(orders.Deps{DB: sc.DB, Ledger: ledger, Audit: auditLog, Logger: sc.Logger}),
		Customers: customers.New(customers.Deps{CustomerHook: sc.CustomerHook, Audit: auditLog, IDs: customerIDs(sc), DB: sc.DB}),
		Discounts: discounts.New(discounts.Deps{DB: sc.DB, MarketDiscounts: policy.MarketDiscounts, Audit: auditLog}),
		Accounts:  accountService,
		Stores:    storeService,
		Themes:    themeService,
		Editor:    editorService,
		Resources: resources.New(resources.Deps{
			DB: sc.DB, Library: library,
		}),
		Analytics: analytics.New(analytics.Deps{Audit: auditLog, DB: sc.DB}),
		Fonts:     fonts.New(fonts.Deps{DB: sc.DB, Assets: sc.Assets, StageFiles: themeService.StageFiles, AssetsBaseURL: sc.Config.AssetsBaseURL, Audit: auditLog}),

		Media:         library,
		StoreArchives: storeArchives,
		StoreErasures: stores.Erasures{DB: sc.DB},
	}
}

func accountMail(sc *svc.ServiceContext) accounts.AccountMailer {
	if sc.Config.ResendKey == "" {
		return nil
	}
	return resend.New(sc.Config.ResendKey, sc.Config.ResendFrom, nil)
}

// customerIDs keys customer ids with the key derivation root (customers.IDs). Without one (some
// tests) the key is derived from an empty root.
func customerIDs(sc *svc.ServiceContext) *customers.IDs {
	ids, err := customers.NewIDs(customers.IDKey(sc.KeyRoot()))
	if err != nil {
		panic(err) // the key is always 32 bytes
	}
	return ids
}
