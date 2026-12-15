package feeds

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestRSSAttributes(t *testing.T) {
	forty := strings.Repeat("白", 40)
	hundred := strings.Repeat("大", 100)
	for _, tc := range []struct{ color, size, wantColor, wantSize string }{
		{" Black / White ", "  Extra \t Large ", "Black/White", "Extra Large"},
		{"Red/red/Blue", "S/M", "Red/Blue", "S/M"},
		{forty, hundred, forty, hundred},
		{forty + "青", hundred + "号", "", ""},
		{forty + "/" + strings.Repeat("黄", 40) + "/" + strings.Repeat("黒", 19), "—", "", ""},
		{"Red/Blue/Green/Yellow", "--", "", ""},
		{"Black//White", "-", "", ""},
		{"Black/—", "  ", "", ""},
		{"#AbC", "M", "", "M"},
		{"Black/#FFFFFF", "M", "", "M"},
		{"#00ffeeAA", "M", "", "M"},
		{"Blue-green", "X-Large", "Blue-green", "X-Large"},
	} {
		item := GenerationItem{ID: "1", Title: "Shirt", Path: "/shirt", Color: tc.color, Size: tc.size}
		row, err := item.rss(GenerationMarket{Currency: "CAD"})
		if err != nil {
			t.Fatal(err)
		}
		if row.Color != tc.wantColor || row.Size != tc.wantSize {
			t.Errorf("(%q,%q) got (%q,%q), want (%q,%q)", tc.color, tc.size, row.Color, row.Size, tc.wantColor, tc.wantSize)
		}
		raw, err := xml.Marshal(row)
		if err != nil || strings.Contains(string(raw), "<g:color>") != (tc.wantColor != "") || strings.Contains(string(raw), "<g:size>") != (tc.wantSize != "") {
			t.Errorf("unexpected XML %s, %v", raw, err)
		}
	}
}
