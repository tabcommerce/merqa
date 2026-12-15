package expr

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/google/cel-go/common/types"
)

var failures atomic.Uint64

func ErrorsTotal() uint64 { return failures.Load() }

func Eligible(ctx context.Context, source string, s Snapshot) bool {
	entry, _ := shared.compile(source)
	if entry == nil || ctx.Err() != nil {
		failures.Add(1)
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	vars := map[string]any{}
	if s.Cart != nil && validCart(s.Cart) {
		vars["cart"] = s.Cart
	}
	if s.Customer != nil && validTags(s.Customer.Tags) {
		vars["customer"] = s.Customer
	}
	if s.Market != "" && len(s.Market) <= maxItems {
		vars["market"] = s.Market
	}
	if !s.Now.IsZero() {
		vars["now"] = s.Now.UTC()
	}
	v, _, err := entry.program.ContextEval(ctx, vars)
	deadline, _ := ctx.Deadline()
	if err != nil || time.Now().After(deadline) || ctx.Err() != nil {
		failures.Add(1)
		return false
	}
	b, ok := v.(types.Bool)
	if !ok {
		failures.Add(1)
		return false
	}
	return bool(b)
}
func validCart(c *Cart) bool {
	if len(c.Currency) > maxItems || c.Lines == nil || len(c.Lines) > maxItems {
		return false
	}
	for _, l := range c.Lines {
		if len(l.Vendor) > maxItems || !validTags(l.Tags) {
			return false
		}
	}
	return true
}
func validTags(tags []string) bool {
	if tags == nil || len(tags) > maxItems {
		return false
	}
	for _, t := range tags {
		if len(t) > maxItems {
			return false
		}
	}
	return true
}
