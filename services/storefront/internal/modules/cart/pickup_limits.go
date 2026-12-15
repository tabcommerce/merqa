package cart

import (
	"math"
	"net/netip"
	"sync"
	"time"

	"tabcommerce.io/storefront/internal/storeapi"
)

// A request spends its cart, network and instance budgets together. Keys expire on demand.
type pickupWindow struct {
	used  int
	until time.Time
}
type pickupLimits struct {
	mu      sync.Mutex
	windows map[string]pickupWindow
	sweep   time.Time
}

func (l *pickupLimits) take(now time.Time, v Visit, op string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.windows == nil {
		l.windows = make(map[string]pickupWindow)
	}
	if !now.Before(l.sweep) {
		for k, w := range l.windows {
			if !w.until.After(now) {
				delete(l.windows, k)
			}
		}
		l.sweep = now.Add(time.Minute)
	}
	ip := v.Shopper.IP
	if a, err := netip.ParseAddr(ip); err == nil && a.Is6() {
		ip = netip.PrefixFrom(a, 64).Masked().String()
	}
	type budget struct {
		key   string
		limit int
		span  time.Duration
	}
	network := op + "/network/" + ip
	cart := op + "/cart/" + string(sessionHash(v.Token))
	var caps []budget
	switch op {
	case "search":
		caps = []budget{{network, 10, time.Minute}, {cart, 30, time.Hour}, {op, 300, time.Minute}}
	case "select":
		caps = []budget{{cart, 3, time.Minute}, {network, 15, time.Minute}, {op, 20, time.Minute}}
	case "verify":
		caps = []budget{{network, 5, time.Minute}, {op, 10, time.Minute}}
	}
	var wait time.Duration
	for _, b := range caps {
		if w := l.windows[b.key]; w.until.After(now) && w.used >= b.limit {
			wait = max(wait, w.until.Sub(now))
		}
	}
	if wait > 0 {
		return &storeapi.CheckoutError{Status: 429, Code: "pickup_search_limited", Message: "Try again shortly.", RetryField: "pickup", RetryAfter: int(math.Ceil(wait.Seconds()))}
	}
	for _, b := range caps {
		w := l.windows[b.key]
		if !w.until.After(now) {
			w = pickupWindow{until: now.Add(b.span)}
		}
		w.used++
		l.windows[b.key] = w
	}
	return nil
}
