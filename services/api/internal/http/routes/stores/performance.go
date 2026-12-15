package stores

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	platformhttp "tabcommerce.io/platform/http"
)

type PerformanceCheck struct {
	ID     string `json:"id" doc:"opcache, opcache_memory, opcache_strings, opcache_files, opcache_revalidation, object_cache, autoload, php_version, xdebug or debug_mode"`
	Status string `json:"status" enum:"pass,warning,critical,unknown" doc:"unknown: the site did not report what this check needs"`
}

type PerformanceSetting struct {
	Directive   string `json:"directive" doc:"php.ini directive"`
	Current     string `json:"current" doc:"Empty when PHP did not report it"`
	Recommended string `json:"recommended"`
}

type PerformancePHP struct {
	Version          string `json:"version"`
	SAPI             string `json:"sapi"`
	MemoryLimitBytes int64  `json:"memory_limit_bytes" doc:"-1 is unlimited"`
	Xdebug           bool   `json:"xdebug"`
}

type PerformanceOPcacheMemory struct {
	UsedBytes   int64 `json:"used_bytes"`
	FreeBytes   int64 `json:"free_bytes"`
	WastedBytes int64 `json:"wasted_bytes"`
}

type PerformanceOPcacheStrings struct {
	BufferBytes int64 `json:"buffer_bytes"`
	UsedBytes   int64 `json:"used_bytes"`
	FreeBytes   int64 `json:"free_bytes"`
}

type PerformanceOPcacheScripts struct {
	Cached  int64 `json:"cached"`
	Keys    int64 `json:"keys"`
	MaxKeys int64 `json:"max_keys"`
}

type PerformanceOPcacheRestarts struct {
	OOM    int64 `json:"oom"`
	Hash   int64 `json:"hash"`
	Manual int64 `json:"manual"`
}

type PerformanceOPcacheSettings struct {
	MemoryMB  int64 `json:"memory_mb"`
	StringsMB int64 `json:"strings_mb"`
	MaxFiles  int64 `json:"max_files"`
}

type PerformanceOPcache struct {
	Available          bool                       `json:"available" doc:"The extension is loaded"`
	Enabled            bool                       `json:"enabled"`
	Readable           bool                       `json:"readable" doc:"False when the host hides the status; the counters are then zero and not judged"`
	Memory             PerformanceOPcacheMemory   `json:"memory"`
	Strings            PerformanceOPcacheStrings  `json:"strings"`
	Scripts            PerformanceOPcacheScripts  `json:"scripts"`
	Hits               int64                      `json:"hits"`
	Misses             int64                      `json:"misses"`
	Restarts           PerformanceOPcacheRestarts `json:"restarts"`
	Full               bool                       `json:"full"`
	ValidateTimestamps bool                       `json:"validate_timestamps"`
	RevalidateSeconds  int64                      `json:"revalidate_seconds"`
	Settings           PerformanceOPcacheSettings `json:"settings"`
}

type PerformanceObjectCache struct {
	Persistent bool `json:"persistent"`
}

type PerformanceDatabase struct {
	AutoloadBytes   int64 `json:"autoload_bytes"`
	AutoloadOptions int64 `json:"autoload_options"`
}

type PerformanceWordPress struct {
	Version       string `json:"version"`
	WooCommerce   string `json:"woocommerce"`
	Bridge        string `json:"bridge"`
	Debug         bool   `json:"debug"`
	SaveQueries   bool   `json:"save_queries"`
	ActivePlugins int64  `json:"active_plugins"`
}

type PerformanceRequest struct {
	BootMS          int64 `json:"boot_ms" doc:"Milliseconds from PHP receiving the request to the report being built"`
	Queries         int64 `json:"queries"`
	IncludedFiles   int64 `json:"included_files"`
	PeakMemoryBytes int64 `json:"peak_memory_bytes"`
}

// PerformanceReport is the shape of a connected site's runtime report (site-performance.md). No store has
// such a site, so no report is produced; the shape stays for the Admin.
type PerformanceReport struct {
	MeasuredAt  string                 `json:"measured_at" format:"date-time"`
	RoundTripMS int64                  `json:"round_trip_ms" doc:"The whole signed call as the platform experienced it"`
	Verdict     string                 `json:"verdict" enum:"good,attention,critical"`
	Checks      []PerformanceCheck     `json:"checks" doc:"Every check, in a fixed order"`
	Recommended []PerformanceSetting   `json:"recommended" doc:"php.ini directives whose value should change"`
	PHP         PerformancePHP         `json:"php"`
	OPcache     PerformanceOPcache     `json:"opcache"`
	ObjectCache PerformanceObjectCache `json:"object_cache"`
	Database    PerformanceDatabase    `json:"database"`
	WordPress   PerformanceWordPress   `json:"wordpress"`
	Request     PerformanceRequest     `json:"request"`
	Edge        *EdgePerformance       `json:"edge,omitempty"`
}

type performanceOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[PerformanceReport]
}

func (h *Handler) registerPerformance(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "getStorePerformance", Method: http.MethodGet, Path: "/api/v1/store/performance", Summary: "Measure a connected site's PHP runtime", Description: "Always refused with 503 woo_not_connected: a store keeps its own data and has no connected site whose PHP runtime could be measured.", Tags: []string{"stores"}, Errors: []int{401, 403, 502, 503, 504}}, h.performance)
}

func (h *Handler) performance(ctx context.Context, _ *struct{}) (*performanceOutput, error) {
	if _, err := identity.Store(ctx); err != nil {
		return nil, err
	}
	return nil, platformhttp.NewHumaError(http.StatusServiceUnavailable, "woo_not_connected", "This store keeps its own data and has no connected site to measure.")
}
