// Package traffic defines normalized aggregate reports shared by API and Jobs.
package traffic

import "time"

type Metrics struct {
	Sessions        int64   `json:"sessions"`
	Users           int64   `json:"users"`
	NewUsers        int64   `json:"new_users"`
	EngagedSessions int64   `json:"engaged_sessions"`
	BounceRate      float64 `json:"bounce_rate"`
}
type Row struct {
	Key     string  `json:"key"`
	Metrics Metrics `json:"metrics"`
	Events  int64   `json:"events"`
}
type Table struct {
	Kind      string `json:"kind"`
	Rows      []Row  `json:"rows"`
	Truncated bool   `json:"truncated"`
}
type Report struct {
	Start       string  `json:"start"`
	End         string  `json:"end"`
	Timezone    string  `json:"timezone"`
	Totals      Metrics `json:"totals"`
	Tables      []Table `json:"tables"`
	Thresholded bool    `json:"thresholded"`
	Sampled     bool    `json:"sampled"`
	OtherRow    bool    `json:"other_row"`
}
type Period struct {
	State       string     `json:"state"`
	Start       string     `json:"start"`
	End         string     `json:"end"`
	UpdatedAt   *time.Time `json:"updated_at"`
	NextRefresh *time.Time `json:"next_refresh"`
	Data        *Report    `json:"data,omitempty"`
}
type Response struct {
	State    string `json:"state"`
	Current  Period `json:"current"`
	Previous Period `json:"previous"`
}
