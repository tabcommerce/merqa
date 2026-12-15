package pricing

import (
	"testing"
	"time"
)

func TestQuoteEndsAtNextSaleBoundary(t *testing.T) {
	// Woo stores absolute seconds. This boundary crosses midnight in Berlin
	// on the spring DST transition day; the checkout clock is not Woo's clock.
	start := time.Date(2026, 3, 28, 23, 0, 0, 0, time.UTC)
	issued := start.Add(-120 * time.Second)
	for _, tc := range []struct {
		at            time.Time
		from, through int64
		price         string
		seconds       int
	}{
		{issued, 0, 0, "6.50", 900},
		{issued, start.Unix(), 0, "10", 120},
		{start, start.Unix(), start.Unix() + 60, "6.50", 61},
		{start.Add(61 * time.Second), start.Unix(), start.Unix() + 60, "10", 900},
	} {
		o, err := ResolveBaseOffer(tc.at, "10", "6.50", "10.00", tc.from, tc.through)
		last := tc.at.Add(time.Duration(tc.seconds-1) * time.Second)
		if err != nil || o.Price != tc.price || o.Override || !o.ValidAt(last) || o.ValidAt(last.Add(time.Second)) || o.ValidAt(tc.at.Add(-time.Second)) {
			t.Fatalf("%+v: offer %+v, error %v", tc, o, err)
		}
	}
	o, err := ResolveBaseOffer(issued, "10", "6.50", "8.75", start.Unix(), 0)
	if err != nil || o.Price != "8.75" || !o.Override || o.ValidAt(start) {
		t.Fatalf("external price: %+v, %v", o, err)
	}
	// Native Woo does not activate a sale price higher than the regular price.
	o, err = ResolveBaseOffer(start, "10", "12", "12.0", 0, 0)
	if err != nil || o.Price != "10" || o.Override {
		t.Fatalf("non-reduction: %+v, %v", o, err)
	}
}

func TestExternalPriceOverrideAndPriorCoverage(t *testing.T) {
	cut := time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC)
	issued := cut.Add(60 * 24 * time.Hour) // the reduction's reference does not roll forward
	o, err := ResolveBaseOffer(issued, "16.00", "12.00", "9.99", 0, 0)
	if err != nil || !o.Override || o.Price != "9.99" {
		t.Fatal(o, err)
	}
	start := cut.Add(-30 * 24 * time.Hour)
	intervals := []PriceInterval{{start.Add(-time.Hour), start.Add(time.Minute), 1220}, {start.Add(time.Minute), cut, 1500}, {cut, issued, 999}}
	if min, ok := PriorPrice(cut, issued, 999, intervals); !ok || min != 1220 {
		t.Fatal(min, ok)
	}
	for _, mutate := range []func([]PriceInterval){
		func(v []PriceInterval) { v[0].From = start.Add(time.Microsecond) },
		func(v []PriceInterval) { v[1].From = v[0].Until.Add(time.Microsecond) },
		func(v []PriceInterval) { v[1].From = v[0].Until.Add(-time.Microsecond) },
		func(v []PriceInterval) { v[2].Until = issued.Add(-time.Microsecond) },
		func(v []PriceInterval) { v[0].Minor = 999 },
		func(v []PriceInterval) { v[2].Minor = 998 },
	} {
		v := append([]PriceInterval(nil), intervals...)
		mutate(v)
		if _, ok := PriorPrice(cut, issued, 999, v); ok {
			t.Fatalf("unproved comparison %+v", v)
		}
	}
}
