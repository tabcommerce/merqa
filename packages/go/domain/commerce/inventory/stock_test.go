package inventory

import "testing"

func TestERPOverwriteUsesAbsoluteObservation(t *testing.T) {
	s := Stock{Quantity: 16, Named: map[int64]int64{1: 4, 2: 5}}
	for _, read := range []int64{12, 12} {
		s.Observe(read, 2)
		if s.Unassigned() != 3 || s.NamedAvailable(1) != 4 || s.NamedAvailable(2) != 5 {
			t.Fatalf("ERP observation adjusted an allocation: %+v", s)
		}
	}
}

func TestPickupLimitedByEachGate(t *testing.T) {
	s := Stock{Quantity: 14, Named: map[int64]int64{1: 8, 2: 3}, Held: map[int64]int64{1: 2}, Reserved: 5}
	if s.Pickup(1) != 6 {
		t.Fatalf("location should limit pickup: %d", s.Pickup(1))
	}
	s.Observe(14, 10)
	if s.Pickup(1) != 4 {
		t.Fatalf("native stock should limit pickup: %d", s.Pickup(1))
	}
	s.Pending = map[int64]int64{1: 5}
	if s.Pickup(1) != 1 || s.Unassigned() != 3 {
		t.Fatal("unconfirmed restock became sellable")
	}
}

func TestNegativeUnassignedBlocksOnlyPickup(t *testing.T) {
	s := Stock{Named: map[int64]int64{1: 6}}
	s.Observe(4, 1)
	if s.Unassigned() != -2 || s.Pickup(1) != 0 || s.NativeAvailable() != 3 {
		t.Fatalf("negative: %+v", s)
	}
	s.Observe(10, 1)
	if !s.NeedsCount() || s.Pickup(1) != 0 || s.NativeAvailable() != 9 {
		t.Fatalf("ERP implicitly reconciled locations: %+v", s)
	}
}
