package proptest

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestGeneratorIsDeterministic(t *testing.T) {
	for seed := range int64(50) {
		a, b := GenInput(NewRand(seed)), GenInput(NewRand(seed))
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("seed %d drew two different inputs", seed)
		}
	}
	if reflect.DeepEqual(GenInput(NewRand(1)), GenInput(NewRand(2))) {
		t.Fatal("different seeds drew the same input")
	}
}

// The generator must reach every combination policy, or the properties guard nothing.
func TestGeneratorCoversPolicies(t *testing.T) {
	var grouped, alone, capped, plain, fixed, tagged int
	for seed := range int64(500) {
		for _, r := range GenInput(NewRand(seed)).Rules {
			switch {
			case !r.Combinable:
				alone++
			case r.ExclusiveGroup != "":
				grouped++
			default:
				plain++
			}
			if r.CapMinor > 0 {
				capped++
			}
			if r.Action.Kind == FixedOff {
				fixed++
			}
			if r.Customer.Mode != "" {
				tagged++
			}
		}
	}
	for name, n := range map[string]int{"grouped": grouped, "non-combinable": alone, "capped": capped, "plain": plain, "fixed": fixed, "customer-tagged": tagged} {
		if n < 50 {
			t.Errorf("only %d %s rules in 500 draws", n, name)
		}
	}
}

func TestShrinkReportsMinimalCounterexample(t *testing.T) {
	// Fails whenever any line has three or more units: the minimum is one line, one rule-free cart.
	prop := func(in Input, _ *Rand) error {
		for _, l := range in.Cart.Lines {
			if l.Quantity >= 3 {
				return errors.New("quantity >= 3")
			}
		}
		return nil
	}
	f := Find(Config{Seed: DefaultSeed, N: 200}, GenInput, prop)
	if f == nil {
		t.Fatal("expected a failure")
	}
	if len(f.Input.Cart.Lines) != 1 || len(f.Input.Rules) != 0 || f.Input.Cart.Lines[0].Quantity > 5 {
		t.Fatalf("not minimal: %s", f)
	}
	if s := f.String(); !strings.Contains(s, "PROPTEST_SEED=") || !strings.Contains(s, "minimal input") {
		t.Fatalf("report lacks replay seed or input: %s", s)
	}
}
