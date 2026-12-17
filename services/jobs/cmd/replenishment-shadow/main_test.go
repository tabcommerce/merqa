package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestShadowTwoCycles(t *testing.T) {
	t.Setenv("POSTGRES_DSN", "invalid")
	data, err := os.ReadFile("testdata/two-cycles.json")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(bytes.NewReader(data), &out); err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Decision string
		Cycle    int
		Price    struct{ Total int64 }
	}
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 5 || rows[2].Decision != "projected" || rows[2].Cycle != 2 || rows[2].Price.Total != 3599 || rows[4].Price.Total != 3300 || rows[4].Cycle != 3 {
		t.Fatal(out.String(), err)
	}
	for _, bad := range []string{string(data) + "{}", strings.Replace(string(data), "\"First\":", "\"Coupon\":\"X\",\"First\":", 1)} {
		out.Reset()
		if err := run(strings.NewReader(bad), &out); err == nil || out.Len() != 0 {
			t.Error("invalid cart accepted")
		}
	}
}
