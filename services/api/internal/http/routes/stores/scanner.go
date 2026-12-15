package stores

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/stores"
	platformhttp "tabcommerce.io/platform/http"
)

// The scan report keeps the shape the Admin reads. A store keeps its own data, so there is no site to
// scan: only checks carries anything (the platform's own readiness checks); the rest is empty.

type ScanCheck struct {
	ID     string `json:"id"`
	Status string `json:"status" enum:"pass,warning,blocked,pending"`
	Detail string `json:"detail"`
}

type ScanPlugin struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Version       string `json:"version"`
	Active        bool   `json:"active"`
	Kind          string `json:"kind"`
	Category      string `json:"category"`
	Status        string `json:"status"`
	Detail        string `json:"detail"`
	TestedVersion string `json:"tested_version"`
}

type ScanHook struct {
	Hook          string `json:"hook"`
	Owner         string `json:"owner"`
	StoreAPIAware bool   `json:"store_api_aware"`
	Replay        string `json:"replay"`
	Detail        string `json:"detail"`
}

type ScanGateway struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Enabled         bool   `json:"enabled"`
	CustomSupported bool   `json:"custom_supported"`
}

type ScanEnvironment struct {
	WordPress          string `json:"wordpress"`
	WooCommerce        string `json:"woocommerce"`
	PHP                string `json:"php"`
	Bridge             string `json:"bridge"`
	HPOS               bool   `json:"hpos"`
	PermalinkStructure string `json:"permalink_structure"`
}

type ScanProductType struct {
	Type  string `json:"type"`
	Count int    `json:"count"`
}

type ScanCatalog struct {
	Products int               `json:"products"`
	Types    []ScanProductType `json:"types"`
}

type ScanShipping struct {
	Zones          int `json:"zones"`
	EnabledMethods int `json:"enabled_methods"`
}

type ScanFinding struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	// PreviousStatus is the severity the last scan had for a finding whose severity changed (new list only).
	PreviousStatus string `json:"previous_status,omitempty" enum:"warning,blocked"`
}

type ScanChanges struct {
	PreviousScannedAt time.Time     `json:"previous_scanned_at"`
	New               []ScanFinding `json:"new"`
	Fixed             []ScanFinding `json:"fixed"`
	Unchanged         []ScanFinding `json:"unchanged"`
}

type EdgePerformance struct {
	Hostname    string `json:"hostname"`
	FirstByteMS int64  `json:"first_byte_ms"`
	CacheStatus string `json:"cache_status,omitempty"`
}

type ScanPerformance struct {
	BridgeRoundTripMS     int64            `json:"bridge_round_trip_ms"`
	PHPBootMS             int64            `json:"php_boot_ms"`
	OPcacheAvailable      bool             `json:"opcache_available"`
	OPcacheEnabled        bool             `json:"opcache_enabled"`
	PersistentObjectCache bool             `json:"persistent_object_cache"`
	Edge                  *EdgePerformance `json:"edge,omitempty"`
}

type ScanReport struct {
	SchemaVersion     int              `json:"schema_version"`
	StoreID           string           `json:"store_id"`
	ScannedAt         string           `json:"scanned_at"`
	RegistryVersion   string           `json:"registry_version"`
	Verdict           string           `json:"verdict" enum:"pass,warning,blocked"`
	Checks            []ScanCheck      `json:"checks"`
	Plugins           []ScanPlugin     `json:"plugins"`
	Hooks             []ScanHook       `json:"hooks"`
	Gateways          []ScanGateway    `json:"gateways"`
	Environment       ScanEnvironment  `json:"environment"`
	Catalog           ScanCatalog      `json:"catalog"`
	Shipping          ScanShipping     `json:"shipping"`
	TaxesEnabled      bool             `json:"taxes_enabled"`
	Changes           *ScanChanges     `json:"changes,omitempty"`
	SourcePerformance *ScanPerformance `json:"source_performance,omitempty"`
}

type scanOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[ScanReport]
}

func (h *Handler) registerScanner(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "scanStoreCompatibility", Method: http.MethodPost, Path: "/api/v1/store/scan", Summary: "Run the store's readiness checks", Description: "No configuration changes. A store keeps its own data, so there is no site to scan: checks carries the platform's own readiness checks (order email) and every other part of the report is empty.", Tags: []string{"stores"}, Errors: []int{401, 403, 502, 503, 504}}, h.scan)
	huma.Register(api, huma.Operation{OperationID: "getStoreGateways", Method: http.MethodGet, Path: "/api/v1/store/gateways", Summary: "Whether Merqa checkout supports the store's payment gateways", Description: "Read from the payment accounts the store bound: one gateway per provider and mode, enabled while the provider accepts charges.", Tags: []string{"stores"}, Errors: []int{401, 403, 503, 504}}, h.gateways)
}

type gatewaysOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[module.GatewayReadiness]
}

func (h *Handler) gateways(ctx context.Context, _ *struct{}) (*gatewaysOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.stores.Gateways(ctx, store)
	if err != nil {
		return nil, mapError(err)
	}
	return &gatewaysOutput{CacheControl: "private, no-store", Body: platformhttp.Data(out)}, nil
}

func (h *Handler) scan(ctx context.Context, _ *struct{}) (*scanOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out := ScanReport{
		SchemaVersion: 1, StoreID: store.String(), ScannedAt: time.Now().UTC().Format(time.RFC3339), Verdict: "pass",
		Checks: []ScanCheck{}, Plugins: []ScanPlugin{}, Hooks: []ScanHook{}, Gateways: []ScanGateway{}, Catalog: ScanCatalog{Types: []ScanProductType{}},
	}
	for _, check := range h.stores.LaunchChecks(ctx, store) {
		out.Checks = append(out.Checks, ScanCheck{ID: check.Code, Status: check.Status, Detail: check.Message})
		if check.Status == "blocked" || (check.Status == "warning" && out.Verdict == "pass") {
			out.Verdict = check.Status
		}
	}
	return &scanOutput{CacheControl: "private, no-store", Body: platformhttp.Data(out)}, nil
}
