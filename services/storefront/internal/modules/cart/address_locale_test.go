package cart

import (
	"regexp"
	"testing"
)

func TestPostalPatterns(t *testing.T) {
	seen := map[string]*regexp.Regexp{}
	count := 0
	for country, p := range addressPolicies {
		pattern := localeFields(country)["postcode"].Pattern
		if pattern == "" {
			continue
		}
		count++
		if _, err := regexp.Compile(pattern); err != nil {
			t.Fatalf("%s: %v", country, err)
		}
		re := p.postal.compiled()
		if re == nil || re.String() != pattern {
			t.Fatalf("%s: server and form patterns differ", country)
		}
		if prev := seen[pattern]; prev != nil && prev != re {
			t.Fatalf("%s: duplicate pattern %q compiled twice", country, pattern)
		}
		seen[pattern] = re
	}
	if count != 181 {
		t.Fatalf("checked %d postal patterns", count)
	}
}
