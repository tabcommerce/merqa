package fonts

import (
	"strings"
	"testing"
)

func TestValidUnicodeRange(t *testing.T) {
	if !ValidUnicodeRange("U+0-FF, U+0131, u+4??") {
		t.Fatal("valid subset rejected")
	}
	for _, invalid := range []string{"", "U+0000;}body{x:y", "U+1234567", strings.Repeat("U+0,", MaxUnicodeRange/4) + "U+1"} {
		if ValidUnicodeRange(invalid) {
			t.Errorf("accepted %.40q", invalid)
		}
	}
}
