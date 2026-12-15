// Package expr evaluates discount eligibility over read-only pricing facts.
package expr

type Diagnostic struct {
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Message string `json:"message"`
}
type Validation struct {
	Valid         bool         `json:"valid"`
	EstimatedCost uint64       `json:"estimated_cost"`
	Errors        []Diagnostic `json:"errors"`
}
