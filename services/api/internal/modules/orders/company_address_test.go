package orders

import (
	"testing"

	"tabcommerce.io/domain/commerce/business"
)

func TestCompanyAddressAfterRename(t *testing.T) {
	quote := &business.BusinessPurchase{Company: "At checkout"}
	contact := OrderAddress{Company: "Buyer entry", FirstName: "Alex", Email: "buyer@example.test", Address1: "Old street"}
	for _, tc := range []struct {
		name                      string
		quote                     *business.BusinessPurchase
		fixedCompany, wantCompany string
	}{
		{"checkout default", quote, "", "At checkout"},
		{"explicit location name", quote, "Warehouse", "Warehouse"},
		{"manual default", nil, "", "Renamed"},
		{"manual explicit name", nil, "Accounts", "Accounts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixed := OrderAddress{Company: tc.fixedCompany, Address1: "New street", Country: "DE"}
			got := companyAddress(fixed, contact, "Renamed", tc.quote)
			want := fixed
			want.Company, want.FirstName, want.Email = tc.wantCompany, contact.FirstName, contact.Email
			if got != want {
				t.Fatalf("address = %+v, want %+v", got, want)
			}
		})
	}
}
