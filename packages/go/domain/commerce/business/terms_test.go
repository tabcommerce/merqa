package business

import "testing"

func TestDeposit(t *testing.T) {
	for _, tc := range []struct {
		total, base int64
		percent     int
		want        int64
	}{
		{1001, 1001, 50, 501}, {1001, 800, 25, 200}, {1, 1, 50, 0}, {100, 100, 0, 0}, {100, 100, 100, 0}, {100, 100, 99, 99}, {100, 100, 1, 1},
	} {
		p := BusinessPurchase{Terms: 30, DepositPercent: tc.percent}
		d := p.FreezeDeposit(tc.total, tc.base, 2)
		if d != tc.want || d == 0 && p.DepositPercent != 0 {
			t.Errorf("%+v: %d, %+v", tc, d, p)
		}
		if d == 501 && (p.DepositAmount != "5.01" || p.BalanceAmount != "5.00") {
			t.Errorf("rounding: %+v", p)
		}
	}
}
func TestLocationTaxAndTerms(t *testing.T) {
	p := CompanyPurchasing{Buyers: map[string]string{"8": "ordering"}, Address: map[string]string{}, Review: true, DepositPercent: 25}
	if _, ok := p.Validate(); ok {
		t.Fatal("deposit without terms")
	}
	p.Terms = 30
	if _, ok := p.Validate(); !ok {
		t.Fatal("addressless review rejected")
	}
	p.TaxExempt = true
	p.ReverseCharge = true
	if _, ok := p.Validate(); ok {
		t.Fatal("contradictory exemptions")
	}
	if !CrossBorderVAT("FR", "DE") || !CrossBorderVAT("FR", "GB") || CrossBorderVAT("DE", "DE") || CrossBorderVAT("GB", "FR") || CrossBorderVAT("", "FR") || CrossBorderVAT("NL", "US") {
		t.Fatal("reverse charge scope")
	}
}

func TestDepositAgreement(t *testing.T) {
	for _, tc := range []struct {
		total, base int64
		percent     int
	}{
		{500, 0, 25}, {501, 1, 25}, {1, 1, 75},
	} {
		p := BusinessPurchase{LocationID: "2", Revision: "1", Terms: 30, DepositPercent: tc.percent}
		if p.FreezeDeposit(tc.total, tc.base, 2) != 0 {
			t.Fatal("unexpected charge")
		}
		saved := Snapshot(p.Encode())
		current := BusinessPurchase{Revision: "2", DepositPercent: tc.percent}
		if saved == nil || saved.DepositPercent != 0 || saved.DepositAmount != "" || saved.BalanceAmount != "" || !saved.MatchesDepositPolicy(current) {
			t.Fatalf("lost agreement or created an unpayable deposit: %+v", saved)
		}
		for _, changed := range []int{0, 30} {
			current.DepositPercent = changed
			if saved.MatchesDepositPolicy(current) {
				t.Fatalf("accepted changed policy %d", changed)
			}
		}
	}
}

func TestLegacyDepositAgreement(t *testing.T) {
	p := Snapshot([]byte(`{"location_id":"2","revision":"1","terms":30}`))
	current := BusinessPurchase{Revision: "1", DepositPercent: 25}
	if !p.MatchesDepositPolicy(current) {
		t.Fatal("unchanged location rejected")
	}
	current.Revision = "2"
	if p.MatchesDepositPolicy(current) {
		t.Fatal("unverified legacy policy accepted")
	}
	current.DepositPercent = 0
	if !p.MatchesDepositPolicy(current) {
		t.Fatal("unchanged zero percent rejected")
	}
}
