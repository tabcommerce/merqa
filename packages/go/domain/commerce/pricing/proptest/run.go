package proptest

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"
)

// DefaultSeed is the fixed CI seed. PROPTEST_SEED overrides it with an integer or "random"
// (the nightly run); PROPTEST_N overrides the iteration count.
const DefaultSeed int64 = 20261210

// Config is one property run: iteration i draws its input from seed Seed+i.
type Config struct {
	Seed int64
	N    int
}

// FromEnv reads PROPTEST_SEED and PROPTEST_N, falling back to DefaultSeed and n.
func FromEnv(t testing.TB, n int) Config {
	t.Helper()
	cfg := Config{Seed: DefaultSeed, N: n}
	switch s := os.Getenv("PROPTEST_SEED"); s {
	case "":
	case "random":
		cfg.Seed = time.Now().UnixNano()
	default:
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			t.Fatalf("PROPTEST_SEED=%q: want an integer or \"random\"", s)
		}
		cfg.Seed = v
	}
	if s := os.Getenv("PROPTEST_N"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 {
			t.Fatalf("PROPTEST_N=%q: want a positive integer", s)
		}
		cfg.N = v
	}
	return cfg
}

// Failure is a counterexample: the seed that drew it, and the input after shrinking.
type Failure struct {
	Seed     int64
	Original error
	Input    Input
	Err      error
}

func (f *Failure) String() string {
	body, _ := json.MarshalIndent(f.Input, "", "  ")
	return fmt.Sprintf("property failed at seed %d (replay: PROPTEST_SEED=%d PROPTEST_N=1)\noriginal: %v\nshrunk:   %v\nminimal input:\n%s",
		f.Seed, f.Seed, f.Original, f.Err, body)
}

// Find runs prop over cfg.N generated inputs and returns the first failure, shrunk, or nil.
func Find(cfg Config, gen func(*Rand) Input, prop Property) *Failure {
	for i := range cfg.N {
		seed := cfg.Seed + int64(i)
		in := gen(NewRand(seed))
		eval := func(c Input) error { return prop(c, NewRand(^seed)) }
		if err := eval(in); err != nil {
			small, smallErr := Shrink(in, err, eval)
			return &Failure{Seed: seed, Original: err, Input: small, Err: smallErr}
		}
	}
	return nil
}

// Check fails t with the minimized counterexample and its seed.
func Check(t testing.TB, cfg Config, gen func(*Rand) Input, prop Property) {
	t.Helper()
	if f := Find(cfg, gen, prop); f != nil {
		t.Fatal(f.String())
	}
}

// Shrink greedily simplifies a failing input while eval keeps failing: fewer rules and lines,
// smaller quantities and prices, fewer conditions. It returns the smallest input found and its error.
func Shrink(in Input, err error, eval func(Input) error) (Input, error) {
	budget := 4000
	for progress := true; progress && budget > 0; {
		progress = false
		for _, c := range candidates(in) {
			if budget--; budget <= 0 {
				break
			}
			if e := eval(c); e != nil {
				in, err, progress = c, e, true
				break
			}
		}
	}
	return in, err
}

func candidates(in Input) []Input {
	var out []Input
	edit := func(f func(*Input) bool) {
		c := in.Clone()
		if f(&c) {
			out = append(out, c)
		}
	}
	for i := range in.Rules {
		edit(func(c *Input) bool { c.Rules = slices.Delete(c.Rules, i, i+1); return true })
	}
	for i := range in.Cart.Lines {
		edit(func(c *Input) bool {
			if len(c.Cart.Lines) == 1 {
				return false
			}
			c.Cart.Lines = slices.Delete(c.Cart.Lines, i, i+1)
			for j := range c.Cart.Lines {
				c.Cart.Lines[j].Index = j
			}
			return true
		})
	}
	for i := range in.Cart.Lines {
		edit(func(c *Input) bool { l := &c.Cart.Lines[i]; ok := l.Quantity > 1; l.Quantity = 1; return ok })
		edit(func(c *Input) bool { l := &c.Cart.Lines[i]; ok := l.Quantity > 2; l.Quantity /= 2; return ok })
		edit(func(c *Input) bool { l := &c.Cart.Lines[i]; ok := l.UnitMinor > 1; l.UnitMinor /= 2; return ok })
		edit(func(c *Input) bool { l := &c.Cart.Lines[i]; ok := l.TaxRateBP != 0; l.TaxRateBP = 0; return ok })
		edit(func(c *Input) bool {
			l := &c.Cart.Lines[i]
			ok := len(l.ProductTags) > 0
			l.ProductTags = nil
			return ok
		})
	}
	for i := range in.Rules {
		edit(func(c *Input) bool {
			r := &c.Rules[i]
			ok := r.Customer.Mode != ""
			r.Customer = CustomerCondition{}
			return ok
		})
		edit(func(c *Input) bool {
			r := &c.Rules[i]
			ok := r.Target.ProductTag != "" || r.Target.Vendor != "" || len(r.Target.VariantIDs) > 0
			r.Target = Target{}
			return ok
		})
		edit(func(c *Input) bool { r := &c.Rules[i]; ok := r.CapMinor != 0; r.CapMinor = 0; return ok })
		edit(func(c *Input) bool { r := &c.Rules[i]; ok := r.Priority != 0; r.Priority = 0; return ok })
		edit(func(c *Input) bool { r := &c.Rules[i]; ok := r.Currency != ""; r.Currency = ""; return ok })
		edit(func(c *Input) bool {
			r := &c.Rules[i]
			ok := r.Action.AmountMinor > 1
			r.Action.AmountMinor /= 2
			return ok
		})
	}
	edit(func(c *Input) bool { ok := len(c.Customer.Tags) > 0; c.Customer.Tags = nil; return ok })
	return out
}
