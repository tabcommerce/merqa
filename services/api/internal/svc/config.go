package svc

import (
	"fmt"
	"net/url"
	"strconv"

	"tabcommerce.io/platform/metagraph"

	"tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/cfbrowser"
	"tabcommerce.io/platform/clientip"
	platformconfig "tabcommerce.io/platform/config"
)

type Config struct {
	CustomerCodeMailKey string
	FeedsPublicOrigin   string
	FeedsShareHost      bool
	ThemeObjects        assetstore.ThemeObjectConfig
	ReviewObjects       assetstore.R2
	// ExitObjects is the private bucket Jobs writes store exit archives to; the API only reads it,
	// for owner downloads (merchant-admin.md "Store exit archive"). Empty: archives are unavailable.
	ExitObjects    assetstore.R2
	ObjectOverlays bool
	CatalogEnabled bool

	ResendKey               string
	ResendFrom              string
	ThemeDevelopmentEnabled bool
	SetupToken              string
	// OperatorToken (OPERATOR_TOKEN) opens the instance operator API; empty leaves it closed.
	OperatorToken string
	// Graph API version for Meta Conversions API dataset checks (packages/contracts/customer-events.md).
	MetaGraphVersion string
	Environment      string
	Address          string
	LogLevel         string
	PostgresDSN      string
	PaymentRefunds   *paymentledger.AdminClient
	// AssetsDir is the local asset store (platform assetstore.Dir).
	AssetsDir string
	// AssetsBaseURL serves asset bodies (<base>/<sha256>/<name>): font files
	// the editor previews. Development defaults to the local storefront.
	AssetsBaseURL string
	// SealingKey opens secrets sealed for the API (admin Bridge secret).
	SealingKey string
	// SealingKeyPrevious lists retiring sealing keys, comma-separated, whose boxes still open
	// (audit R8 PLT-15). Keep a key here while any box sealed for it remains.
	SealingKeyPrevious string
	// SealingWriteVersioned writes versioned sealed boxes (key id inside). Turn it on only after
	// Storefront, Jobs and every regional node read them.
	SealingWriteVersioned bool
	// KeyDerivationRoot is what derived keys come from: app session signing and member
	// pseudonyms, app event signing secrets, customer ids. Empty means SEALING_KEY; set it to the
	// old SEALING_KEY before rotating that key so these stay as they are.
	KeyDerivationRoot string
	// StorefrontSealingPublicKey seals the storefront Bridge secret so only
	// Storefront can open it.
	StorefrontSealingPublicKey string
	// PreviewOrigin is the preview origin pattern, fixed or with a {token} label.
	PreviewOrigin string
	// ThemeSnapshots: the jobs of this deployment capture store theme previews (cfbrowser.ThemeCapture).
	ThemeSnapshots bool
	// StorefrontOrigin is the storefront origin pattern, with {handle}; new
	// stores get the platform host <handle>.<domain>.
	StorefrontOrigin string
	// AdminOrigin is the Admin's own origin (ADMIN_ORIGIN), the audience of a Merqa Host
	// sign-in ticket (host-sso.md). Empty leaves Host sign-in off.
	AdminOrigin     string
	AppDirectoryURL string
	// SecureCookies sets Secure on the session cookie (everywhere but
	// development, which runs on plain http).
	SecureCookies bool
	// ClientIP finds the client address behind trusted proxies for rate
	// limits (TRUSTED_PROXIES, CLIENT_IP_HEADER).
	ClientIP clientip.Resolver
	// Media is optional (config_media.go).
	Media MediaConfig
}

func NewConfig() (Config, error) {
	if err := platformconfig.LoadDotEnv(); err != nil {
		return Config{}, err
	}
	cfg := Config{
		CustomerCodeMailKey: platformconfig.String("CUSTOMER_CODE_MAIL_KEY", ""),
		ThemeObjects:        assetstore.ThemeObjectConfigFromEnv(),
		ResendKey:           platformconfig.String("RESEND_API_KEY", ""),
		ResendFrom:          platformconfig.String("RESEND_FROM", ""),
		SetupToken:          platformconfig.String("ADMIN_SETUP_TOKEN", ""),
		FeedsPublicOrigin:   platformconfig.FeedsOrigin(),
		Address:             platformconfig.ListenAddress(platformconfig.String("PORT", "8080")),
		LogLevel:            platformconfig.String("LOG_LEVEL", "info"),
	}
	var err error
	if cfg.Environment, err = platformconfig.Environment(); err != nil {
		return Config{}, err
	}
	if cfg.ReviewObjects, err = assetstore.ReviewObjectsFromEnv(); err != nil {
		return Config{}, err
	}
	if cfg.ExitObjects, err = assetstore.ExitObjectsFromEnv(); err != nil {
		return Config{}, err
	}
	cfg.AppDirectoryURL = platformconfig.String("MERQA_APP_DIRECTORY_URL", "")
	var enabledError error
	cfg.CatalogEnabled, enabledError = strconv.ParseBool(platformconfig.String("THEME_CATALOG_ENABLED", "true"))
	if enabledError != nil {
		return Config{}, fmt.Errorf("THEME_CATALOG_ENABLED must be a boolean")
	}
	cfg.CatalogEnabled = cfg.CatalogEnabled && cfg.AppDirectoryURL != ""
	cfg.ObjectOverlays, enabledError = strconv.ParseBool(platformconfig.String("THEME_OBJECT_OVERLAYS", "false"))
	if enabledError != nil {
		return Config{}, fmt.Errorf("THEME_OBJECT_OVERLAYS must be true or false")
	}
	cfg.ThemeDevelopmentEnabled, enabledError = strconv.ParseBool(platformconfig.String("THEME_DEVELOPMENT_ENABLED", "true"))
	if enabledError != nil {
		return Config{}, fmt.Errorf("THEME_DEVELOPMENT_ENABLED must be true or false")
	}
	required := map[string]*string{
		"POSTGRES_DSN":                  &cfg.PostgresDSN,
		"ASSETS_DIR":                    &cfg.AssetsDir,
		"SEALING_KEY":                   &cfg.SealingKey,
		"STOREFRONT_SEALING_PUBLIC_KEY": &cfg.StorefrontSealingPublicKey,
		"PREVIEW_ORIGIN":                &cfg.PreviewOrigin,
		"STOREFRONT_ORIGIN":             &cfg.StorefrontOrigin,
	}
	for name, target := range required {
		value, err := platformconfig.Required(name)
		if err != nil {
			return Config{}, err
		}
		*target = value
	}
	if _, err := platformconfig.ParsePreview(cfg.PreviewOrigin, platformconfig.String("PREVIEW_DOMAIN", ""), cfg.Environment); err != nil {
		return Config{}, err
	}
	cfg.ThemeSnapshots = cfbrowser.ThemeCaptureFromEnv(cfg.Environment).Enabled()
	cfg.SealingKeyPrevious = platformconfig.String("SEALING_KEY_PREVIOUS", "")
	cfg.KeyDerivationRoot = platformconfig.String("KEY_DERIVATION_ROOT", "")
	cfg.PaymentRefunds, err = paymentledger.NewAdminClient(platformconfig.String("ADMIN_PAYMENTS_ADDRESS", ""), platformconfig.String("ADMIN_PAYMENTS_SIGNING_SEED", ""))
	if err != nil {
		return Config{}, err
	}
	if cfg.SealingWriteVersioned, enabledError = strconv.ParseBool(platformconfig.String("SEALING_WRITE_VERSIONED", "false")); enabledError != nil {
		return Config{}, fmt.Errorf("SEALING_WRITE_VERSIONED must be true or false")
	}
	if platformconfig.String("DEV_STORE_ID", "") != "" {
		return Config{}, fmt.Errorf("DEV_STORE_ID is gone: sign in to the Admin instead (services/api/README.md)")
	}
	cfg.MetaGraphVersion = platformconfig.String("META_GRAPH_VERSION", "")
	if err := validateMetaConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateAccountMail(cfg); err != nil {
		return Config{}, err
	}
	cfg.FeedsShareHost = platformconfig.String("MERQA_ADMIN_LISTEN_ADDR", "") != ""
	cfg.SecureCookies = cfg.Environment != platformconfig.Development
	cfg.AdminOrigin = platformconfig.String("ADMIN_ORIGIN", "")
	// Only the installer’s two distinct loopback hosts may use plain HTTP in production.
	if u, e := url.Parse(cfg.AdminOrigin); e == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && platformconfig.String("PUBLIC_SCHEME", "") == "http" && platformconfig.String("MERQA_ADMIN_HOSTS", "") == "127.0.0.1" && platformconfig.String("MERQA_STOREFRONT_HOSTS", "") == "localhost" {
		cfg.SecureCookies = false
	}
	var clientIPError error
	if cfg.ClientIP, clientIPError = clientip.FromEnv(); clientIPError != nil {
		return Config{}, clientIPError
	}
	cfg.AssetsBaseURL = platformconfig.String("ASSETS_BASE_URL", "")
	if cfg.AssetsBaseURL == "" {
		if cfg.Environment != "development" {
			return Config{}, fmt.Errorf("ASSETS_BASE_URL is required outside development (the asset domain, e.g. https://assets.example.com)")
		}
		cfg.AssetsBaseURL = "http://localhost:8081/assets"
	}
	if cfg.FeedsPublicOrigin != "" {
		u, err := url.Parse(cfg.FeedsPublicOrigin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
			return Config{}, fmt.Errorf("FEEDS_PUBLIC_ORIGIN requires the HTTPS feeds host without a path")
		}
	}
	if err := loadOptionalConfig(&cfg); err != nil {
		return Config{}, err
	}
	cfg.OperatorToken = platformconfig.String("OPERATOR_TOKEN", "")
	if cfg.OperatorToken != "" && len(cfg.OperatorToken) < 32 {
		return Config{}, fmt.Errorf("OPERATOR_TOKEN must be at least 32 characters (for example: openssl rand -hex 32)")
	}
	return cfg, nil
}

func validateMetaConfig(c Config) error {
	if c.MetaGraphVersion != "" && !metagraph.ValidVersion(c.MetaGraphVersion) {
		return fmt.Errorf("META_GRAPH_VERSION must look like v27.0")
	}
	return nil
}
