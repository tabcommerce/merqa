package notifications

import "testing"

func TestSuppressionPolicy(t *testing.T) {
	for _, tc := range []struct {
		reason        string
		transactional bool
		blocks        bool
	}{
		{SuppressionBounced, true, true}, {SuppressionBounced, false, true},
		{SuppressionComplained, true, false}, {SuppressionComplained, false, true},
		{"", true, false}, {"", false, false},
	} {
		if got := Blocks(tc.reason, tc.transactional); got != tc.blocks {
			t.Errorf("Blocks(%q, %t) = %t", tc.reason, tc.transactional, got)
		}
	}
	for raw, want := range map[string]string{"Ana <Ana@Example.TEST>": "ana@example.test", " b@x.test ": "b@x.test", "nope": "", "a@b\r\nBcc: c@d": "", "": ""} {
		if got := SuppressionAddress(raw); got != want {
			t.Errorf("SuppressionAddress(%q) = %q, want %q", raw, got, want)
		}
	}
}
