package replenishment

import (
	"testing"
	"time"
)

func TestResolveFoldAndGap(t *testing.T) {
	z, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for wall, want := range map[string]string{"2026-03-08 02:30": "2026-03-08 07:00", "2026-11-01 01:30": "2026-11-01 05:30"} {
		const format = "2006-01-02 15:04"
		at, err := time.Parse(format, wall)
		if err != nil {
			t.Fatal(err)
		}
		if got := Resolve(at, z).Format(format); got != want {
			t.Errorf("%s resolved to %s, want %s", wall, got, want)
		}
	}
}
