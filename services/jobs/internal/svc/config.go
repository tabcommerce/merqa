package svc

import (
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"strconv"
	"time"

	"tabcommerce.io/platform/assetstore"
	platformconfig "tabcommerce.io/platform/config"
	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/metagraph"
)

type Config struct {
	ThemeObjects  assetstore.ThemeObjectConfig
	ReviewObjects assetstore.R2
	// ExitObjects is the private bucket of generated store exit archives and
	// ExitStagingDir the local directory one generation is assembled in
	// (merchant-admin.md "Store exit archive"). Without them no archive is built.
	ExitObjects    assetstore.R2
	ExitStagingDir string
	AssetsDir      string
	FeedStagingDir string
	// Graph API version for Meta Conversions API delivery (packages/contracts/customer-events.md).
	MetaGraphVersion string
	Environment      string
	Address          string
	LogLevel         string
	Postgres         platformdb.PoolConfig
	// SealingKey opens sealed data needed by native background jobs.
	SealingKey string
	// SealingKeyPrevious lists retiring sealing keys whose boxes still open (audit R8 PLT-15).
	SealingKeyPrevious string
	// KeyDerivationRoot is what app event signing secrets come from; empty means SEALING_KEY.
	// It must match the API's.
	KeyDerivationRoot string

	// AdminOrigin is where staff emails link (orders, payment settings).
	AdminOrigin string
	// StoreConcurrency bounds how many stores one per-store sweep visits at once.
	StoreConcurrency int
}

func NewConfig() (Config, error) {
	if err := platformconfig.LoadDotEnv(); err != nil {
		return Config{}, err
	}
	cfg := Config{
		ThemeObjects:   assetstore.ThemeObjectConfigFromEnv(),
		FeedStagingDir: platformconfig.String("FEED_STAGING_DIR", ""),
		AssetsDir:      platformconfig.String("ASSETS_DIR", ""),
		Address:        platformconfig.ListenAddress(platformconfig.String("PORT", "8082")),
		LogLevel:       platformconfig.String("LOG_LEVEL", "info"),
		AdminOrigin:    platformconfig.String("ADMIN_ORIGIN", "https://admin.merqa.app"),
	}
	if cfg.FeedStagingDir != "" {
		if !filepath.IsAbs(cfg.FeedStagingDir) {
			return Config{}, fmt.Errorf("FEED_STAGING_DIR must be absolute")
		}
		if cfg.AssetsDir != "" && assetstore.ValidatePrivateRoot(cfg.FeedStagingDir, cfg.AssetsDir) != nil {
			return Config{}, fmt.Errorf("FEED_STAGING_DIR must be separate from ASSETS_DIR")
		}
	}
	var err error
	if cfg.ReviewObjects, err = assetstore.ReviewObjectsFromEnv(); err != nil {
		return Config{}, err
	}
	if cfg.ExitObjects, err = assetstore.ExitObjectsFromEnv(); err != nil {
		return Config{}, err
	}
	cfg.ExitStagingDir = platformconfig.String("EXIT_STAGING_DIR", "")
	if cfg.ExitObjects.Bucket != "" && cfg.ExitStagingDir == "" {
		// Beside the assets, outside them: /var/lib/merqa/exit-staging in the official image. Jobs creates it.
		if cfg.ExitStagingDir = DefaultExitStagingDir(cfg.AssetsDir); cfg.ExitStagingDir == "" {
			return Config{}, fmt.Errorf("EXIT_R2_* needs EXIT_STAGING_DIR, an absolute directory outside ASSETS_DIR (it defaults to exit-staging beside an absolute ASSETS_DIR)")
		}
	}
	if cfg.ExitObjects.Bucket == "" && cfg.ExitStagingDir != "" {
		// Without the bucket nothing is built, so the directory is unused: a warning, not a start that fails
		// (and restarts) over a variable that changes nothing.
		slog.Warn("EXIT_STAGING_DIR is set but EXIT_R2_* is not: store exit archives are off and the directory is unused", "exit_staging_dir", cfg.ExitStagingDir)
		cfg.ExitStagingDir = ""
	}
	if cfg.ExitStagingDir != "" {
		if !filepath.IsAbs(cfg.ExitStagingDir) {
			return Config{}, fmt.Errorf("EXIT_STAGING_DIR must be absolute")
		}
		if cfg.AssetsDir != "" && assetstore.ValidatePrivateRoot(cfg.ExitStagingDir, cfg.AssetsDir) != nil {
			return Config{}, fmt.Errorf("EXIT_STAGING_DIR must be separate from ASSETS_DIR")
		}
	}
	if cfg.Environment, err = platformconfig.Environment(); err != nil {
		return Config{}, err
	}
	if u, err := url.Parse(cfg.AdminOrigin); cfg.AdminOrigin != "" && (err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "") {
		return Config{}, fmt.Errorf("ADMIN_ORIGIN must be an http(s) origin")
	}
	dsn, err := platformconfig.Required("POSTGRES_DSN")
	if err != nil {
		return Config{}, err
	}
	// ListDueFeedConnections selects across stores under the full 12m feed sweep.
	// Audit/data retention have 10m for repeated 1,000-row batches, event_cleanup
	// has 30s for 1,000 messages and theme_gc has 20s for its bounded statements.
	// Allow the longest fixed database work window; shorter task deadlines still apply.
	cfg.Postgres, err = platformdb.PoolConfigFromEnv(dsn, func(key string) string { return platformconfig.String(key, "") }, 4, 12*time.Minute)
	if err != nil {
		return Config{}, err
	}
	if cfg.Postgres.MaxConns < 2 || cfg.Postgres.MaxConns > 500 {
		return Config{}, fmt.Errorf("POSTGRES_MAX_CONNS must be a whole number from 2 to 500")
	}
	if cfg.SealingKey, err = platformconfig.Required("SEALING_KEY"); err != nil {
		return Config{}, err
	}
	cfg.SealingKeyPrevious = platformconfig.String("SEALING_KEY_PREVIOUS", "")
	cfg.KeyDerivationRoot = platformconfig.String("KEY_DERIVATION_ROOT", "")
	cfg.MetaGraphVersion = platformconfig.String("META_GRAPH_VERSION", "")
	if cfg.MetaGraphVersion != "" && !metagraph.ValidVersion(cfg.MetaGraphVersion) {
		return Config{}, fmt.Errorf("META_GRAPH_VERSION must look like v27.0")
	}

	cfg.Postgres.Jobs = true
	jobsMax := cfg.Postgres.MaxConns
	composed := platformconfig.String("MERQA_ROLE", "") == "all"
	if composed {
		jobsMax = cfg.Postgres.ComposedJobsMax()
	}
	cfg.StoreConcurrency = DefaultStoreConcurrency(jobsMax)
	if raw := platformconfig.String("JOB_STORE_CONCURRENCY", ""); raw != "" {
		cfg.StoreConcurrency, err = strconv.Atoi(raw)
		if err != nil || cfg.StoreConcurrency < 1 || cfg.StoreConcurrency > 64 {
			return Config{}, fmt.Errorf("JOB_STORE_CONCURRENCY must be a whole number from 1 to 64")
		}
	}
	if composed {
		cfg.StoreConcurrency = min(cfg.StoreConcurrency, int(jobsMax)/2)
	} else if cfg.StoreConcurrency > int(jobsMax)/2 {
		return Config{}, fmt.Errorf("JOB_STORE_CONCURRENCY must be at most half of POSTGRES_MAX_CONNS")
	}

	return cfg, nil
}

// DefaultStoreConcurrency leaves capacity for other simultaneous sweeps, status writes and River.
func DefaultStoreConcurrency(poolSize int32) int {
	return max(1, min(64, int(poolSize)/4))
}

// DefaultExitStagingDir is the exit archive staging directory used when EXIT_R2_* is configured without
// EXIT_STAGING_DIR: exit-staging next to an absolute ASSETS_DIR, or "" when there is none.
func DefaultExitStagingDir(assets string) string {
	if !filepath.IsAbs(assets) {
		return ""
	}
	parent := filepath.Dir(filepath.Clean(assets))
	if parent == filepath.Dir(parent) && parent == filepath.Clean(assets) {
		return ""
	}
	return filepath.Join(parent, "exit-staging")
}
