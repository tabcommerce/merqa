package publicapi

import (
	"testing"

	"tabcommerce.io/api/internal/modules/orders"
)

// An address saved after payment that the Bridge did not apply reaches the app as pending_address; none is null.
func TestPublicPickupPointPendingAddress(t *testing.T) {
	p := &orders.PickupPoint{ID: "1000001", Recipient: orders.PickupRecipient{FirstName: "Lena"}}
	if publicPickupPoint(p).PendingAddress != nil {
		t.Fatal("pending address without one")
	}
	p.PendingAddress = &orders.PickupRecipient{FirstName: "Lena", Address1: "Torstraße 5", City: "Berlin", Postcode: "10119", Country: "DE"}
	out := publicPickupPoint(p)
	if out.PendingAddress == nil || out.PendingAddress.Address1 != "Torstraße 5" || out.PendingAddress.Country != "DE" {
		t.Fatalf("pending address = %+v", out.PendingAddress)
	}
}
