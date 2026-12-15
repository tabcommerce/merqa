// Package speedcomparison defines the stored and wire measurements and their admission policy.
package speedcomparison

import "time"

const (
	UserAgent     = "Mozilla/5.0 (Linux; Android 14; Mobile) AppleWebKit/537.36 Chrome/131.0 Mobile Safari/537.36 MerqaSpeedBot/1.0"
	QueueTTL      = 10 * time.Minute
	RunTTL        = 3 * time.Minute
	AdmissionLock = 496220231
)

type SpeedComparisonMetrics struct {
	FirstByteMS  int64 `json:"first_byte_ms"`
	HTMLTimeMS   int64 `json:"html_time_ms"`
	HTMLBytes    int64 `json:"html_bytes"`
	BlockingRefs int   `json:"blocking_refs"`
}

// SpeedComparisonPhase is one side's median for one visit, or why it has none (site-performance.md, closed reason set).
type SpeedComparisonPhase struct {
	Metrics   *SpeedComparisonMetrics `json:"metrics,omitempty"`
	Reason    string                  `json:"reason,omitempty" enum:"origin_on_merqa,firewall,maintenance,password,origin_blocked,preview_password,unavailable,redirect,timeout,error"`
	BlockedBy string                  `json:"blocked_by,omitempty" enum:"cloudflare,sucuri,aws_waf,wordfence,host_security" doc:"With reason firewall, when the firewall could be named"`
	Cache     string                  `json:"cache,omitempty" enum:"cached,uncached,mixed,unknown"`
}

// ProductNameLimit bounds the product title carried in a report, in characters.
const ProductNameLimit = 120

type SpeedComparisonSide struct {
	URL  string               `json:"url,omitempty" format:"uri"`
	Cold SpeedComparisonPhase `json:"cold"`
	Warm SpeedComparisonPhase `json:"warm"`
}
type SpeedComparisonPage struct {
	Kind      string              `json:"kind" enum:"home,collection,product"`
	Name      string              `json:"name,omitempty" maxLength:"120" doc:"The measured product's title, on the product page only"`
	WordPress SpeedComparisonSide `json:"wordpress"`
	Merqa     SpeedComparisonSide `json:"merqa"`
}
type SpeedComparisonReport struct {
	Status       string                `json:"status" enum:"empty,queued,running,reported,expired"`
	Availability string                `json:"availability" enum:"available,connection_required,platform_primary_required,measuring,cooldown,store_limit,global_limit,disabled"`
	RetryAt      *time.Time            `json:"retry_at,omitempty"`
	MeasuredAt   *time.Time            `json:"measured_at,omitempty"`
	AttemptedAt  *time.Time            `json:"attempted_at,omitempty" doc:"Only for expired: when the run that did not finish was requested"`
	Pages        []SpeedComparisonPage `json:"pages"`
}

type SpeedComparisonTargetsRequest struct {
	ProductID int64 `json:"product_id,omitempty" minimum:"1" maximum:"9007199254740991"`
}

type Targets struct {
	StoreID       string `json:"store_id"`
	HomeURL       string `json:"home_url"`
	ShopURL       string `json:"shop_url"`
	ProductURL    string `json:"product_url"`
	ProductHandle string `json:"product_handle"`
	ProductName   string `json:"product_name"`
}

type SpeedComparisonPolicy struct {
	StoreDaily      int `json:"store_daily"`
	GlobalDaily     int `json:"global_daily"`
	CooldownMinutes int `json:"cooldown_minutes"`
}

type SpeedComparisonOverrides struct {
	StoreDaily      *int `json:"store_daily,omitempty" minimum:"0" maximum:"100"`
	GlobalDaily     *int `json:"global_daily,omitempty" minimum:"0" maximum:"1000"`
	CooldownMinutes *int `json:"cooldown_minutes,omitempty" minimum:"1" maximum:"1440"`
}

func (o SpeedComparisonOverrides) Effective() SpeedComparisonPolicy {
	p := SpeedComparisonPolicy{StoreDaily: 3, GlobalDaily: 100, CooldownMinutes: 15}
	if o.StoreDaily != nil {
		p.StoreDaily = *o.StoreDaily
	}
	if o.GlobalDaily != nil {
		p.GlobalDaily = *o.GlobalDaily
	}
	if o.CooldownMinutes != nil {
		p.CooldownMinutes = *o.CooldownMinutes
	}
	return p
}
