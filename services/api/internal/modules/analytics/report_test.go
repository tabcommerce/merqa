package analytics

import "testing"

func TestReportRange(t *testing.T) {
	for _, tc := range []struct {
		start, end string
		valid      bool
	}{
		{"", "", true}, {"2026-10-01", "2026-10-07", true}, {"2024-02-29", "2024-02-29", true},
		{"2026-02-29", "2026-03-01", false}, {"2026-10-02", "2026-10-01", false},
		{"2025-01-01", "2026-01-01", true}, {"2025-01-01", "2026-01-02", false},
		{"", "2026-01-01", false}, {"2026-1-1", "2026-01-01", false},
	} {
		t.Run(tc.start+"_"+tc.end, func(t *testing.T) {
			err := validateReportRange(ReportInput{Start: tc.start, End: tc.end})
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
}
