// Package inventory plans against a snapshot of one store and Woo source. It
// does not reserve stock: only native Woo reservations can exclude a checkout.
package inventory

import "math"

// Stock describes one tracked owner, not a concrete variant. Held contains
// location attribution of other live native reservations, not separate holds.
// Pending is the part of a named balance credited by an unfinished restock.
type Stock struct {
	Quantity, Reserved   int64
	Named, Held, Pending map[int64]int64
	Unverified           bool
}

// Observe replaces both native observations. Persist the verification flag,
// not the derived difference: a later native write is not a physical count.
func (s *Stock) Observe(quantity, reserved int64) {
	s.Quantity, s.Reserved = quantity, reserved
	s.Unverified = s.NeedsCount()
}

// Unassigned preserves native debt, rather than turning it into a named sale.
func (s Stock) Unassigned() int64 {
	n := s.Quantity
	for _, balance := range s.Named {
		if n < math.MinInt64+balance {
			return math.MinInt64
		}
		n -= balance
	}
	return n
}

func (s Stock) NeedsCount() bool {
	return s.Unverified || s.Unassigned() < 0
}

func (s Stock) NativeAvailable() int64 {
	return max(0, max(0, s.Quantity)-s.Reserved)
}

func (s Stock) NamedAvailable(location int64) int64 {
	if s.NeedsCount() {
		return 0
	}
	return max(0, max(0, s.Named[location]-s.Pending[location])-s.Held[location])
}

func (s Stock) Pickup(location int64) int64 {
	return min(s.NamedAvailable(location), s.NativeAvailable())
}
