package orders

import (
	"context"
	"errors"
	"regexp"

	"tabcommerce.io/api/internal/modules/audit"
)

// FulfillmentLocation is one location the order ships from, in plan order.
type FulfillmentLocation struct {
	LocationID  int64                     `json:"location_id" doc:"0 = Unassigned"`
	Name        string                    `json:"name"`
	CountryCode string                    `json:"country_code"`
	State       string                    `json:"state"`
	City        string                    `json:"city"`
	Postcode    string                    `json:"postcode"`
	Address     string                    `json:"address"`
	Phone       string                    `json:"phone"`
	Lines       []FulfillmentLocationLine `json:"lines"`
}

// FulfillmentLocationLine is an order line's planned quantity at the location.
type FulfillmentLocationLine struct {
	ItemID      int64 `json:"item_id" doc:"Order line item id"`
	Quantity    int   `json:"quantity" doc:"Planned at this location"`
	Unfulfilled int   `json:"unfulfilled" doc:"Planned here and not yet shipped from here"`
	Backorder   bool  `json:"backorder" doc:"A shortfall waiting for stock"`
}

// LocationMove moves unfulfilled quantity of one line from one location to another.
type LocationMove struct {
	ItemID         int64 `json:"item_id" minimum:"1" doc:"Order line item id"`
	FromLocationID int64 `json:"from_location_id" minimum:"0" doc:"0 = Unassigned"`
	ToLocationID   int64 `json:"to_location_id" minimum:"1" doc:"An active named location"`
	Quantity       int   `json:"quantity" minimum:"1" maximum:"10000"`
}

// LocationChangeInput is one change of where an order ships from.
type LocationChangeInput struct {
	Moves           []LocationMove `json:"moves" minItems:"1" maxItems:"100"`
	ExpectedVersion string         `json:"expected_version" minLength:"1" maxLength:"128" pattern:"^[A-Za-z0-9_-]+$" doc:"The order's location_version"`
	IdempotencyKey  string         `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$" doc:"One per change; a repeat answers the first result, a changed repeat is refused"`
}

var ErrLocationChangeInvalid = errors.New("choose at least one line quantity to move to another location, then try again")

var (
	safeVersion = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	safeKey     = regexp.MustCompile(`^[A-Za-z0-9_-]{16,100}$`)
)

// LocationRefusal is the store refusing a location change or a shipment's location.
type LocationRefusal = Refusal

func validLocationChange(in LocationChangeInput) bool {
	if len(in.Moves) < 1 || len(in.Moves) > 100 || !safeVersion.MatchString(in.ExpectedVersion) || !safeKey.MatchString(in.IdempotencyKey) {
		return false
	}
	seen := map[LocationMove]bool{}
	for _, m := range in.Moves {
		if m.ItemID < 1 || m.FromLocationID < 0 || m.ToLocationID < 1 || m.FromLocationID == m.ToLocationID || m.Quantity < 1 || m.Quantity > 10000 {
			return false
		}
		key := LocationMove{ItemID: m.ItemID, FromLocationID: m.FromLocationID, ToLocationID: m.ToLocationID}
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

// ChangeLocations validates and audits the request. Moving a placed order's stock between locations
// is not available: the order ships from where checkout planned it.
func (s *Service) ChangeLocations(ctx context.Context, actor audit.Actor, orderID int64, in LocationChangeInput) (Order, error) {
	if orderID < 1 || !validLocationChange(in) {
		return Order{}, ErrLocationChangeInvalid
	}
	err := unavailable("Changing the location of an existing order is unavailable.")
	s.audit(ctx, actor, audit.Write{
		Action: "order.change_locations", ResourceType: "order", ResourceID: ref(orderID),
		Request: map[string]any{"request_id": in.IdempotencyKey, "moves": len(in.Moves)},
	}, err)
	return Order{}, err
}
