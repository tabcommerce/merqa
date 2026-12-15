package pricing

// OrderDiscountAllocation is one persisted rule-by-line debit in the order
// currency's minor units. Order events read these rows by rule and line ID.
type OrderDiscountAllocation struct {
	RuleID      int64 `json:"rule_id"`
	LineID      int64 `json:"line_id"`
	AmountMinor int64 `json:"amount_minor"`
}
