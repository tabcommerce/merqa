package business

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestCompanyCatalogAssignments(t *testing.T) {
	p := CompanyPurchasing{Catalog: "legacy", Buyers: map[string]string{}, Address: map[string]string{}}
	if !slices.Equal(p.AssignedCatalogs(), []string{"legacy"}) {
		t.Fatal("single-catalog policy was lost")
	}
	full := make([]string, 25)
	for i := range full {
		full[i] = fmt.Sprintf("tier-%d", i)
	}
	p.SetCatalogs(full)
	if _, ok := p.Validate(); !ok || p.Catalog != full[0] || !slices.Equal(p.CatalogIDs, full) {
		t.Fatalf("full assignment rejected: %+v", p)
	}
	for _, ids := range [][]string{append(full, "extra"), {"a", "a"}, {"a", ""}, {"a", strings.Repeat("a", 49)}, {"a", "two words"}} {
		p.SetCatalogs(ids)
		if _, ok := p.Validate(); ok {
			t.Errorf("accepted invalid assignment %v", ids)
		}
	}
	p.SetCatalogs([]string{})
	if _, ok := p.Validate(); !ok || p.Catalog != "" || len(p.AssignedCatalogs()) != 0 {
		t.Fatalf("did not clear the assignment: %+v", p)
	}
}

func TestCompanyCatalogAgreement(t *testing.T) {
	var policy LocationPolicy
	policy.SetCatalogs([]string{"a", "b"})
	current := BusinessPurchase{LocationID: "1"}
	policy.ApplyPolicy(&current, "", "")
	policy.CatalogIDs[1] = "mutated"
	quote := Snapshot(current.Encode())
	if quote == nil || quote.Catalog != "a" || !slices.Equal(quote.CatalogIDs, []string{"a", "b"}) {
		t.Fatalf("lost catalog snapshot: %+v", quote)
	}
	for _, tc := range []struct {
		catalogs []string
		match    bool
	}{
		{[]string{"b", "a"}, true},
		{[]string{"a"}, false},
		{[]string{"a", "c"}, false},
		{[]string{"a", "b", "c"}, false},
		{nil, false},
	} {
		policy.SetCatalogs(tc.catalogs)
		policy.ApplyPolicy(&current, "", "")
		if quote.MatchesCatalogs(current) != tc.match {
			t.Errorf("unexpected comparison with %v", tc.catalogs)
		}
	}
	legacy := Snapshot([]byte(`{"location_id":"1","catalog":"a"}`))
	policy.SetCatalogs([]string{"a"})
	policy.ApplyPolicy(&current, "", "")
	if !legacy.MatchesCatalogs(current) || quote.MatchesCatalogs(*legacy) {
		t.Fatal("legacy agreement must match only its single catalog")
	}
}
