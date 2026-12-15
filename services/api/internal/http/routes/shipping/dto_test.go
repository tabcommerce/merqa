package shipping

import (
	"encoding/json"
	"strings"
	"testing"

	module "tabcommerce.io/api/internal/modules/shipping"
)

// The shipping editor reads whether the reported weight limits may be lower than the carriers' (pickup-points.md
// "Admin"): limits_narrowed is always present, true only when the Shipping app measured a limit with a sample parcel.
func TestShippingPickupLimitsNarrowed(t *testing.T) {
	for _, narrowed := range []bool{false, true} {
		raw, err := json.Marshal(snapshotDTO(module.Snapshot{Pickup: module.Pickup{State: module.PickupReady, ProviderName: "Sendcloud", LimitsNarrowed: narrowed,
			Carriers: []module.PickupCarrier{{Code: "dhl", Name: "DHL", Countries: []string{"DE"}}}}}))
		if err != nil {
			t.Fatal(err)
		}
		want := `"limits_narrowed":false`
		if narrowed {
			want = `"limits_narrowed":true`
		}
		if !strings.Contains(string(raw), want) {
			t.Fatalf("pickup without %s: %s", want, raw)
		}
	}
}

// The pickup option editor names the countries where tax by state stops pickup points (pickup-points.md "Tax"):
// state_tax_countries is always present, [] when there are none.
func TestShippingPickupStateTaxCountries(t *testing.T) {
	for _, tc := range []struct {
		in   []string
		want string
	}{{nil, `"state_tax_countries":[]`}, {[]string{"DE", "IT"}, `"state_tax_countries":["DE","IT"],"state_tax_anywhere":false`}} {
		raw, err := json.Marshal(snapshotDTO(module.Snapshot{Pickup: module.Pickup{State: module.PickupReady, StateTaxCountries: tc.in}}))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), tc.want) {
			t.Fatalf("want %s in %s", tc.want, raw)
		}
	}
}
