package observability

import "time"

// BacklogSampleGap bounds the interval between consecutive minute observations.
const BacklogSampleGap = 2 * time.Minute

// BacklogSignal is the measurement and episode state committed by the Jobs sampler.
type BacklogSignal struct {
	Key          string     `json:"key"`
	State        string     `json:"state" enum:"within_bounds,breached,recovering"`
	Since        *time.Time `json:"since,omitempty" doc:"First observation of the current breach or recovery period."`
	AgeSeconds   *int64     `json:"age_seconds,omitempty"`
	AgeLimit     int64      `json:"age_limit_seconds,omitempty"`
	Count        *int64     `json:"count,omitempty"`
	CountLimit   int64      `json:"count_limit,omitempty"`
	Used         *int64     `json:"used,omitempty" doc:"Recipient units reserved today (UTC)."`
	Limit        *float64   `json:"limit,omitempty" doc:"Daily capacity in recipient units."`
	Percent      *float64   `json:"percent,omitempty"`
	PercentLimit int64      `json:"percent_limit,omitempty" doc:"Alert threshold when the share has positive capacity."`
}
