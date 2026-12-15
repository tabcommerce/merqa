package storefront

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/storefront/internal/storeapi"
)

func TestSubscriberLookupBudget(t *testing.T) {
	now := time.Now()
	c := newSubscriberCache(func() time.Time { return now })
	store, other := uuid.New(), uuid.New()
	var calls int
	load := func(ctx context.Context) (storeapi.MarketingShopper, error) {
		calls++
		return storeapi.MarketingShopper{Known: true, SubscriptionID: 77}, nil
	}
	read := func(store uuid.UUID, credential string) bool {
		return c.resolve(context.Background(), subscriberKeyFor(store, "", credential), load).Known
	}
	for i := 0; i < subscriberLookupsPerMinute; i++ {
		if !read(store, fmt.Sprint(i)) {
			t.Fatal("early refusal", i)
		}
	}
	now = now.Add(time.Minute - time.Millisecond)
	if read(store, "overflow") || !read(store, "0") || calls != subscriberLookupsPerMinute {
		t.Fatal("warm hit or rolling admission", calls)
	}
	if !read(other, "0") || calls != subscriberLookupsPerMinute+1 {
		t.Fatal("cross-store collision or refusal")
	}
	now = now.Add(time.Millisecond)
	if !read(store, "overflow") || calls != subscriberLookupsPerMinute+2 {
		t.Fatal("budget did not recover")
	}
	now = now.Add(9 * time.Minute)
	if !read(store, "0") || calls != subscriberLookupsPerMinute+3 {
		t.Fatal("cached beyond ten minutes")
	}
}

func TestSubscriberLookupPrivacyAndFailureRecovery(t *testing.T) {
	now := time.Now()
	c := newSubscriberCache(func() time.Time { return now })
	store := uuid.New()
	const credential = "private@example.test|signed-session"
	key := subscriberKeyFor(store, credential, "cart")
	if key != subscriberKeyFor(store, credential, "different-cart") || key == subscriberKeyFor(store, "", credential) {
		t.Fatal("key must match Woo credential precedence and type")
	}
	var calls int
	read := func() storeapi.MarketingShopper {
		return c.resolve(context.Background(), key, func(ctx context.Context) (storeapi.MarketingShopper, error) {
			calls++
			if calls == 1 {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 750*time.Millisecond {
					t.Fatal("unbounded origin read")
				}
				<-ctx.Done()
				return storeapi.MarketingShopper{Known: true}, ctx.Err()
			}
			return storeapi.MarketingShopper{Known: true, SubscriptionID: 91}, nil
		})
	}
	if read().Known || read().Known || calls != 1 {
		t.Fatal("failure did not fail closed with short backoff")
	}
	now = now.Add(time.Minute)
	if read().SubscriptionID != 91 || read().SubscriptionID != 91 || calls != 2 {
		t.Fatal("failed lookup poisoned cache")
	}
	// Inspect the actual resident key and value with an email-bearing sentinel credential.
	for k, e := range c.entries {
		if k.store != store || k.digest != sha256.Sum256([]byte("customer\x00"+credential)) ||
			strings.Contains(fmt.Sprintf("%#v %#v", k, *e), "private@example.test") {
			t.Fatal("cache retained private input")
		}
	}
}

func TestSubscriberLookupCoalescesAndForgetsInFlightResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newSubscriberCache(time.Now)
		key := subscriberKeyFor(uuid.New(), "", "cart")
		ctx := context.Background()
		var calls atomic.Int32
		entered, release := make(chan struct{}), make(chan struct{})
		load := func(ctx context.Context) (storeapi.MarketingShopper, error) {
			if calls.Add(1) == 1 {
				close(entered)
				<-release
			}
			return storeapi.MarketingShopper{Known: true, SubscriptionID: 9}, nil
		}
		const readers = 20
		done := make(chan storeapi.MarketingShopper, readers)
		for range readers {
			go func() { done <- c.resolve(ctx, key, load) }()
		}
		<-entered
		synctest.Wait() // All followers have reached the pending lookup.
		close(release)
		for range readers {
			if !(<-done).Known {
				t.Fatal("concurrent subscriber missed")
			}
		}
		if calls.Load() != 1 {
			t.Fatalf("%d origin reads for one credential", calls.Load())
		}
		c.forget(key)
		entered = make(chan struct{})
		release = make(chan struct{})
		go func() {
			done <- c.resolve(ctx, key, func(context.Context) (storeapi.MarketingShopper, error) {
				close(entered)
				<-release
				return storeapi.MarketingShopper{Known: true, SubscriptionID: 9}, nil
			})
		}()
		<-entered
		c.forget(key)
		close(release)
		if (<-done).Known {
			t.Fatal("in-flight result outlived invalidation")
		}
		if c.resolve(ctx, key, load).SubscriptionID != 9 || calls.Load() != 2 {
			t.Fatal("stale result repopulated cache")
		}
	})
}

func TestSubscriberCapacityPreservesLiveLimits(t *testing.T) {
	for _, limit := range []struct {
		name                   string
		capacity, keysPerStore int
	}{
		{"entries", maxSubscriberEntries, subscriberLookupsPerMinute},
		{"store budgets", maxSubscriberBudgets, 1},
	} {
		t.Run(limit.name, func(t *testing.T) {
			now := time.Now()
			c := newSubscriberCache(func() time.Time { return now })
			var reads int
			load := func(context.Context) (storeapi.MarketingShopper, error) {
				reads++
				return storeapi.MarketingShopper{}, nil
			}
			var store uuid.UUID
			var first subscriberKey
			for i := 0; i < limit.capacity; i++ {
				if i%limit.keysPerStore == 0 {
					store = uuid.New()
				}
				k := subscriberKeyFor(store, "", fmt.Sprint(i))
				if i == 0 {
					first = k
				}
				c.resolve(context.Background(), k, load)
			}
			fresh := subscriberKeyFor(uuid.New(), "", "fresh")
			c.resolve(context.Background(), fresh, load)
			c.resolve(context.Background(), first, load)
			if reads != limit.capacity {
				t.Fatal("saturation evicted a live negative or admitted overflow", reads)
			}
			now = now.Add(subscriberLookupTTL)
			c.resolve(context.Background(), fresh, load)
			if reads != limit.capacity+1 || len(c.entries) != 1 || len(c.budgets) != 1 {
				t.Fatal("expired state did not release capacity")
			}
		})
	}
}
