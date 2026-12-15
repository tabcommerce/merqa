package pricing

import "time"

// PriceInterval is a proved, half-open period, never a pair of mirror samples.
type PriceInterval struct {
	From, Until time.Time
	Minor       int64
}

// PriorPrice expects intervals overlapping the window in ascending start
// order, for one public unit, source, market, currency, scale and tax basis.
func PriorPrice(reduction, issued time.Time, current int64, periods []PriceInterval) (int64, bool) {
	if current < 0 || reduction.IsZero() || issued.Before(reduction) {
		return 0, false
	}
	start := reduction.Add(-30 * 24 * time.Hour)
	next := start
	var min int64 = -1
	for i, p := range periods {
		if !p.Until.After(p.From) || p.Minor < 0 || (i == 0 && p.From.After(start)) || (i > 0 && !p.From.Equal(next)) || !p.Until.After(start) {
			return 0, false
		}
		if p.From.Before(reduction) && (min < 0 || p.Minor < min) {
			min = p.Minor
		}
		if p.Until.After(reduction) && p.Minor != current {
			return 0, false
		}
		next = p.Until
	}
	if next.Before(issued) || min <= current {
		return 0, false
	}
	return min, true
}
