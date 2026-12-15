package products

import (
	"errors"
	"testing"
)

func TestTypeChangeOnlyTurnsSimpleIntoVariable(t *testing.T) {
	ptr := func(s string) *string { return &s }

	got, err := typeChange("simple", ptr("variable"))
	if err != nil || got == nil || *got != "variable" {
		t.Fatalf("simple → variable = %v, %v", got, err)
	}
	for _, same := range []struct{ current, requested string }{{"simple", "simple"}, {"variable", "variable"}} {
		if got, err := typeChange(same.current, ptr(same.requested)); err != nil || got != nil {
			t.Fatalf("%s → %s should send nothing, got %v, %v", same.current, same.requested, got, err)
		}
	}
	if got, err := typeChange("variable", nil); err != nil || got != nil {
		t.Fatalf("no type asked = %v, %v", got, err)
	}
	// Turning a product with variants back into a simple one would orphan them.
	if _, err := typeChange("variable", ptr("simple")); !errors.Is(err, ErrTypeChange) {
		t.Fatalf("variable → simple err = %v", err)
	}
}
