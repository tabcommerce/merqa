package csvdata

import (
	"strings"
	"testing"
)

func TestCSVBoundsAndQuotedValues(t *testing.T) {
	table, err := Read("\ufeffid,name\r\n1,\"A, B\nC\"\r\n", 100, 1024)
	if err != nil || table.Rows[0][1] != "A, B\nC" {
		t.Fatalf("%+v %v", table, err)
	}
	for _, csv := range []string{"id,id\n1,2\n", "id,name\n1\n", "id\n1\n2\n", strings.Repeat("x", 1025)} {
		if _, err := Read(csv, 1, 1024); err == nil {
			t.Fatalf("accepted %q", csv)
		}
	}
}
func TestCSVSpreadsheetEscapingRoundTrips(t *testing.T) {
	values := []string{"=SUM(1,2)", "  @test", "\t+12", "-command", "'=literal", "ordinary", "'quote"}
	for _, v := range values {
		safe := SpreadsheetCell(v)
		if v != "ordinary" && !strings.HasPrefix(safe, "'") {
			t.Fatalf("unsafe %q", safe)
		}
		if RestoreCell(safe) != v {
			t.Fatalf("roundtrip %q -> %q", v, safe)
		}
	}
}
