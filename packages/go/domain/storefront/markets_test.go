package storefront

import (
	"tabcommerce.io/domain/storefront/data"
	"testing"
)

func TestConsentMarketDirectory(t *testing.T) {
	for _, tc := range []struct {
		mode      string
		countries []string
		required  bool
	}{
		{"", []string{"US", "CH:ZH"}, true}, {"", []string{"GB"}, true}, {"", []string{"DE"}, true}, {"", []string{"IS"}, true}, {"", []string{"US", "CA"}, false},
		{"required", []string{"US"}, true}, {"legacy", []string{"DE"}, false}, {"invalid", []string{"US"}, true}, {"", nil, true},
	} {
		s := Selection{Market: data.Market{ConsentMode: tc.mode, Countries: tc.countries}}
		if s.ConsentRequired() != tc.required {
			t.Errorf("%+v", tc)
		}
	}
}
