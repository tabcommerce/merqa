package inventory

import "math"

// RouteLine is a tracked, shippable cart line. The caller resolves the owner
// and backorder policy from the product, never from shopper-supplied IDs.
type RouteLine struct {
	Key        string
	OwnerID    int64
	Quantity   int64
	Backorders bool
}

// CanPickup checks a single store's resolved cart and location. The caller
// checks that the location is active, offers pickup and serves the country.
func CanPickup(lines []RouteLine, stocks map[int64]Stock, location int64) bool {
	if location <= 0 || len(lines) == 0 {
		return false
	}
	left := make(map[int64]int64)
	for _, line := range lines {
		available, seen := left[line.OwnerID]
		if !seen {
			available = stocks[line.OwnerID].Pickup(location)
		}
		if line.OwnerID <= 0 || line.Quantity <= 0 || line.Quantity > available {
			return false
		}
		left[line.OwnerID] = available - line.Quantity
	}
	return true
}

// ShipmentLine retains the cart key for the subsequent R3 price lookup.
type ShipmentLine struct {
	Key       string
	OwnerID   int64
	Quantity  int64
	Backorder bool
}

type Shipment struct {
	LocationID int64 // zero is Unassigned
	Lines      []ShipmentLine
}

// Route plans tracked lines only. Candidates are distinct named locations in
// rank order, already filtered by the server for the shipping destination.
// activeLocations counts active named locations before that filter (R5.7).
// A false result is a refusal, never a partial shipment plan.
func Route(lines []RouteLine, stocks map[int64]Stock, candidates []int64, activeLocations int) ([]Shipment, bool) {
	remaining := make([]int64, len(lines))
	need := make(map[int64]int64)
	native := make(map[int64]int64)
	var total int64
	for i, line := range lines {
		s, ok := stocks[line.OwnerID]
		if !ok || line.OwnerID <= 0 || line.Quantity <= 0 || line.Quantity > math.MaxInt64-total {
			return nil, false
		}
		remaining[i] = line.Quantity
		need[line.OwnerID] += line.Quantity
		native[line.OwnerID] = s.NativeAvailable()
		total += line.Quantity
	}
	available := make([]map[int64]int64, len(candidates))
	for i, location := range candidates {
		available[i] = make(map[int64]int64, len(need))
		for owner := range need {
			available[i][owner] = stocks[owner].NamedAvailable(location)
		}
	}
	assigned := make(map[int64][]ShipmentLine)
	for total > 0 {
		// A candidate filling the whole cart always has the highest score.
		// Strict comparison preserves the first rank on every tie.
		best, most := -1, int64(0)
		for i, balances := range available {
			var score int64
			for owner, balance := range balances {
				score += min(balance, need[owner], native[owner])
			}
			if score > most {
				best, most = i, score
			}
			if score == total {
				break
			}
		}
		if best < 0 {
			break
		}
		location := candidates[best]
		for i, line := range lines {
			owner := line.OwnerID
			q := min(remaining[i], available[best][owner], native[owner])
			if q == 0 {
				continue
			}
			assigned[location] = append(assigned[location], ShipmentLine{line.Key, owner, q, false})
			remaining[i] -= q
			available[best][owner] -= q
			native[owner] -= q
			need[owner] -= q
		}
		available[best] = nil // Everything this location could fill has been assigned.
		total -= most
	}
	// After named stock is placed, only free Unassigned stock can back a
	// residual. During recount attribution is unknown: use the native gate.
	for owner, q := range need {
		s := stocks[owner]
		if q > 0 && !s.NeedsCount() {
			native[owner] = min(native[owner], max(0, s.Unassigned()-s.Held[0]))
		}
	}
	for i, line := range lines {
		if q := min(remaining[i], native[line.OwnerID]); q > 0 {
			assigned[0] = append(assigned[0], ShipmentLine{line.Key, line.OwnerID, q, false})
			native[line.OwnerID] -= q
			remaining[i] -= q
		}
		if q := remaining[i]; q > 0 {
			if !line.Backorders || len(candidates) == 0 || stocks[line.OwnerID].NeedsCount() {
				return nil, false
			}
			assigned[candidates[0]] = append(assigned[candidates[0]], ShipmentLine{line.Key, line.OwnerID, q, true})
		}
	}
	if activeLocations == 1 && len(assigned) > 1 {
		// R5.7: quote one parcel, not separate named and Unassigned
		// parcels. Keep the unbacked units identifiable as backorders.
		var filled, backorders []ShipmentLine
		for i, line := range lines {
			if q := line.Quantity - remaining[i]; q > 0 {
				filled = append(filled, ShipmentLine{line.Key, line.OwnerID, q, false})
			}
			if q := remaining[i]; q > 0 {
				backorders = append(backorders, ShipmentLine{line.Key, line.OwnerID, q, true})
			}
		}
		return []Shipment{{0, append(filled, backorders...)}}, true
	}
	var shipments []Shipment
	for _, location := range candidates {
		if entries := assigned[location]; len(entries) != 0 {
			shipments = append(shipments, Shipment{location, entries})
		}
	}
	if entries := assigned[0]; len(entries) != 0 {
		shipments = append(shipments, Shipment{0, entries})
	}
	return shipments, true
}
