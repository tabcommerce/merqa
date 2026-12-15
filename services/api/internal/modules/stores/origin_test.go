package stores

import (
	"slices"
	"testing"
)

// A store name never claims a platform label the operator needs: the built-in
// names and the label each configured platform host occupies under the suffix.
func TestCandidateHostsSkipReservedLabels(t *testing.T) {
	o, err := ParseOrigin("https://{handle}.shops.example")
	if err != nil {
		t.Fatal(err)
	}
	o = o.Reserve("console.shops.example", "https://files.shops.example/assets", "https://{token}.pv.shops.example", "https://elsewhere.example")
	for _, name := range []string{"Ops", "Login", "Billing", "Support", "Origin", "Admin", "Console", "files", "PV"} {
		hosts, err := o.candidateHosts(name)
		if err != nil || len(hosts) == 0 {
			t.Fatalf("%s: %v %v", name, hosts, err)
		}
		if bare := Handle(name) + ".shops.example"; slices.Contains(hosts, bare) {
			t.Errorf("%s may claim %s", name, bare)
		}
	}
	for _, name := range []string{"Atelier", "Elsewhere"} {
		if hosts, _ := o.candidateHosts(name); len(hosts) == 0 || hosts[0] != Handle(name)+".shops.example" {
			t.Errorf("%s lost its own host: %v", name, hosts)
		}
	}
}
