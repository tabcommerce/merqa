package svc

import (
	"strings"
	"time"

	"tabcommerce.io/platform/assetstore"
	platformconfig "tabcommerce.io/platform/config"
)

type Config struct {
	PublicMedia                                  assetstore.R2
	UGCHost                                      string
	CheckoutPaymentsAddress, CheckoutSigningSeed string
	CustomerCodeAPIOrigin, CustomerCodeMailKey   string

	ThemeObjects assetstore.ThemeObjectConfig
	Environment  string
	Address      string
	LogLevel     string
	// PostgresDSN is used read-only: themes, preview sessions, domains and
	// the sealed storefront connection secret (architecture §4.5).
	PostgresDSN string
	// SealingKey opens the secrets sealed for Storefront.
	SealingKey string
	// SealingKeyPrevious lists retiring sealing keys whose boxes still open (audit R8 PLT-15).
	SealingKeyPrevious string
	// AssetsBaseURL prefixes theme asset URLs (<base>/<sha256>/<name>).
	AssetsBaseURL string
	// ShopOrigin identifies native media URLs independently of the theme asset CDN.
	ShopOrigin string
	// AssetsDir, when set, serves /assets from the local asset store
	// (development only; production serves R2 directly).
	AssetsDir string
	// PreviewDomain is the parent domain of preview hosts.
	PreviewDomain string
	// AdminOrigin may frame previews and message the editor bridge.
	AdminOrigin string
	// Secure marks TLS termination in front of the service.
	Secure       bool
	PollInterval time.Duration
	// CheckoutTimeout bounds placing an order (Store API checkout, payment
	// included). A lost answer is reconciled, never resent (architecture §7.1).
	CheckoutTimeout time.Duration
	// ClientIPHeader names the header carrying the shopper's address when an
	// Edge proxies Storefront (e.g. CF-Connecting-IP); empty uses the
	// connection's address. Only set it when every request comes through
	// that proxy, or shoppers could claim any address.
	ClientIPHeader string
}

func NewConfig() (Config, error) {
	if err := platformconfig.LoadDotEnv(); err != nil {
		return Config{}, err
	}
	cfg := Config{
		ShopOrigin:              strings.TrimSuffix(strings.Replace(platformconfig.String("STOREFRONT_ORIGIN", ""), "{handle}.", "", 1), "/"),
		PublicMedia:             assetstore.PublicMediaFromEnv(),
		CheckoutPaymentsAddress: platformconfig.String("PAYMENTS_LISTEN", "127.0.0.1:8094"), CheckoutSigningSeed: platformconfig.String("STOREFRONT_PAYMENTS_SIGNING_SEED", ""),
		CustomerCodeAPIOrigin: platformconfig.String("CUSTOMER_CODE_API_ORIGIN", ""), CustomerCodeMailKey: platformconfig.String("CUSTOMER_CODE_MAIL_KEY", ""),
		ThemeObjects: assetstore.ThemeObjectConfigFromEnv(),
		Address:      platformconfig.ListenAddress(platformconfig.String("PORT", "8081")),
		LogLevel:     platformconfig.String("LOG_LEVEL", "info"),
		AssetsDir:    platformconfig.String("ASSETS_DIR", ""),
		Secure:       platformconfig.String("PUBLIC_SCHEME", "https") == "https",
		// ponytail: one trusted header, no proxy chain parsing; set by the Edge (M3).
		ClientIPHeader: platformconfig.String("CLIENT_IP_HEADER", ""),
	}
	var err error
	if cfg.Environment, err = platformconfig.Environment(); err != nil {
		return Config{}, err
	}
	cfg.SealingKeyPrevious = platformconfig.String("SEALING_KEY_PREVIOUS", "")
	required := map[string]*string{
		"POSTGRES_DSN":    &cfg.PostgresDSN,
		"SEALING_KEY":     &cfg.SealingKey,
		"ASSETS_BASE_URL": &cfg.AssetsBaseURL,

		"ADMIN_ORIGIN": &cfg.AdminOrigin,
	}
	for name, target := range required {
		value, err := platformconfig.Required(name)
		if err != nil {
			return Config{}, err
		}
		*target = value
	}
	cfg.PreviewDomain = platformconfig.String("PREVIEW_DOMAIN", "")
	if origin := platformconfig.String("PREVIEW_ORIGIN", ""); origin != "" {
		p, e := platformconfig.ParsePreview(origin, cfg.PreviewDomain, cfg.Environment)
		if e != nil {
			return Config{}, e
		}
		cfg.PreviewDomain = p.Domain
	} else if _, err := platformconfig.Required("PREVIEW_DOMAIN"); err != nil {
		return Config{}, err
	}
	interval, err := time.ParseDuration(platformconfig.String("THEME_POLL_INTERVAL", "5s"))
	if err != nil {
		return Config{}, err
	}
	cfg.PollInterval = interval
	if cfg.CheckoutTimeout, err = time.ParseDuration(platformconfig.String("CHECKOUT_TIMEOUT", "60s")); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
