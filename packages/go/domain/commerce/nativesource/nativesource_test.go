package nativesource

import (
	"encoding/hex"
	"testing"

	"github.com/google/uuid"
)

// The values are stored in rows other services read: they are fixed, not an implementation detail.
func TestSourceValuesAreFixed(t *testing.T) {
	store := uuid.MustParse("7f1c1c1e-58a4-4d0b-9c7e-0d6f6f3b2a10")
	if got := hex.EncodeToString(OriginKey(store)); got != "ce80140ce7f461339de50cc4288f324bc017ca1800568a800c2790ea423148e8" {
		t.Fatalf("origin key %s", got)
	}
	if ID(store) != store {
		t.Fatal("the source id of a store's own rows is the store id")
	}
}
