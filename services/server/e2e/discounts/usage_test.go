package discounts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
)

// CheckoutCommand is one storefront checkout submission. Key is the idempotency key of the
// command: resubmitting the same key is a replay.
type CheckoutCommand struct {
	Key   string
	Email string
	Code  string
}

// CheckoutOutcome reports whether the order was placed with the code redeemed. A rejected
// checkout has no OrderID; a checkout placed without the discount has Redeemed false.
type CheckoutOutcome struct {
	OrderID  string
	Redeemed bool
}

// UsageDriver is what the usage scenario needs from a running store.
type UsageDriver interface {
	// CreateLimitedCode creates an active code rule with a total usage limit.
	CreateLimitedCode(ctx context.Context, code string, limit int) error
	Quote(ctx context.Context, cmd CheckoutCommand) error
	Checkout(ctx context.Context, cmd CheckoutCommand) (CheckoutOutcome, error)
	Cancel(ctx context.Context, orderID string) error
	// Redemptions counts the code's live (unreleased) redemptions in the database.
	Redemptions(ctx context.Context, code string) (int, error)
}

const (
	usageLimit   = 10
	usageBuyers  = 50
	usageCodeKey = "D8-TEN"
)

// runUsageScenario: 50 concurrent buyers race for 10 redemptions; a replayed command neither
// claims again nor changes its order; cancelling releases exactly once; the freed slot is
// claimable once more and then the limit holds again.
func runUsageScenario(ctx context.Context, d UsageDriver) error {
	if err := d.CreateLimitedCode(ctx, usageCodeKey, usageLimit); err != nil {
		return fmt.Errorf("create code: %w", err)
	}
	cmds := make([]CheckoutCommand, usageBuyers)
	outs := make([]CheckoutOutcome, usageBuyers)
	errs := make([]error, usageBuyers)
	var wg sync.WaitGroup
	for i := range cmds {
		cmds[i] = CheckoutCommand{Key: fmt.Sprintf("race-%02d", i), Email: fmt.Sprintf("buyer%02d@example.test", i), Code: usageCodeKey}
		wg.Go(func() { errs[i] = d.Quote(ctx, cmds[i]) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("prepare discounted carts: %w", err)
	}
	// A cart is repriced when its address changes. Finish that step for all
	// buyers before allowing a checkout to consume any of the ten slots.
	for i := range cmds {
		wg.Go(func() { outs[i], errs[i] = d.Checkout(ctx, cmds[i]) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("concurrent checkout: %w", err)
	}
	winner, loser := -1, -1
	won := 0
	for i, o := range outs {
		if o.Redeemed {
			won++
			if winner < 0 {
				winner = i
			}
		} else if loser < 0 {
			loser = i
		}
	}
	if won != usageLimit {
		return fmt.Errorf("%d of %d concurrent checkouts redeemed a code limited to %d", won, usageBuyers, usageLimit)
	}
	if err := expectRedemptions(ctx, d, usageLimit, "after the race"); err != nil {
		return err
	}

	for _, i := range []int{winner, loser} {
		again, err := d.Checkout(ctx, cmds[i])
		if err != nil {
			return fmt.Errorf("replay %s: %w", cmds[i].Key, err)
		}
		if again != outs[i] {
			return fmt.Errorf("replay of %s returned %+v, first submission returned %+v", cmds[i].Key, again, outs[i])
		}
	}
	if err := expectRedemptions(ctx, d, usageLimit, "after replays"); err != nil {
		return err
	}

	for range 2 {
		if err := d.Cancel(ctx, outs[winner].OrderID); err != nil {
			return fmt.Errorf("cancel %s: %w", outs[winner].OrderID, err)
		}
		if err := expectRedemptions(ctx, d, usageLimit-1, "after cancelling one order (twice)"); err != nil {
			return err
		}
	}

	late := []CheckoutCommand{{Key: "late-1", Email: "late1@example.test", Code: usageCodeKey}, {Key: "late-2", Email: "late2@example.test", Code: usageCodeKey}}
	for i, want := range []bool{true, false} {
		o, err := d.Checkout(ctx, late[i])
		if err != nil {
			return fmt.Errorf("checkout %s: %w", late[i].Key, err)
		}
		if o.Redeemed != want {
			return fmt.Errorf("checkout %s redeemed=%v after the release, want %v", late[i].Key, o.Redeemed, want)
		}
	}
	return expectRedemptions(ctx, d, usageLimit, "after the freed slot was claimed")
}

func expectRedemptions(ctx context.Context, d UsageDriver, want int, when string) error {
	got, err := d.Redemptions(ctx, usageCodeKey)
	if err != nil {
		return fmt.Errorf("count redemptions %s: %w", when, err)
	}
	if got != want {
		return fmt.Errorf("%d live redemptions %s, want %d", got, when, want)
	}
	return nil
}

// CASE-D8-E2E-USAGE
func TestUsageLimitReplayAndReleaseEndToEnd(t *testing.T) {
	t.Run("fake", func(t *testing.T) {
		if err := runUsageScenario(t.Context(), newFakeUsage(fakeUsageFaults{})); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("rejects", func(t *testing.T) {
		for name, f := range map[string]fakeUsageFaults{
			"check-then-claim race": {race: true},
			"replay claims again":   {noIdempotency: true},
			"cancel never releases": {noRelease: true},
			"cancel releases twice": {doubleRelease: true},
		} {
			if err := runUsageScenario(t.Context(), newFakeUsage(f)); err == nil {
				t.Errorf("%s: scenario passed a faulty store", name)
			} else {
				t.Logf("%s: %v", name, err)
			}
		}
	})
	t.Run("store", func(t *testing.T) {
		if err := runUsageScenario(t.Context(), realUsageDriver(t)); err != nil {
			t.Fatal(err)
		}
	})
}

type fakeUsageFaults struct{ race, noIdempotency, noRelease, doubleRelease bool }

// fakeUsage is an in-memory store with a row-locked usage counter. With race set, every buyer
// reads the counter, waits until all buyers have read it, and only then claims.
type fakeUsage struct {
	faults  fakeUsageFaults
	mu      sync.Mutex
	limit   int
	live    map[string]bool // order ID -> redemption not yet released
	byKey   map[string]CheckoutOutcome
	orders  int
	readers sync.WaitGroup
}

func newFakeUsage(f fakeUsageFaults) *fakeUsage {
	d := &fakeUsage{faults: f, live: map[string]bool{}, byKey: map[string]CheckoutOutcome{}}
	if f.race {
		d.readers.Add(usageBuyers)
	}
	return d
}

func (d *fakeUsage) CreateLimitedCode(_ context.Context, _ string, limit int) error {
	d.limit = limit
	return nil
}

func (d *fakeUsage) count() int {
	n := 0
	for _, live := range d.live {
		if live {
			n++
		}
	}
	return n
}

func (d *fakeUsage) Quote(context.Context, CheckoutCommand) error { return nil }

func (d *fakeUsage) Checkout(_ context.Context, cmd CheckoutCommand) (CheckoutOutcome, error) {
	d.mu.Lock()
	if o, ok := d.byKey[cmd.Key]; ok && !d.faults.noIdempotency {
		d.mu.Unlock()
		return o, nil
	}
	free := d.count() < d.limit
	if d.faults.race && len(d.byKey) < usageBuyers {
		d.mu.Unlock()
		d.readers.Done()
		d.readers.Wait()
		d.mu.Lock()
	}
	defer d.mu.Unlock()
	d.orders++
	o := CheckoutOutcome{OrderID: fmt.Sprintf("order-%d", d.orders), Redeemed: free}
	if free {
		d.live[o.OrderID] = true
	}
	d.byKey[cmd.Key] = o
	return o, nil
}

func (d *fakeUsage) Cancel(_ context.Context, orderID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.faults.noRelease:
	case d.faults.doubleRelease:
		d.live[orderID] = false
		for id, live := range d.live {
			if live && id != orderID {
				d.live[id] = false
				break
			}
		}
	default:
		d.live[orderID] = false
	}
	return nil
}

func (d *fakeUsage) Redemptions(context.Context, string) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.count(), nil
}

func realUsageDriver(t *testing.T) UsageDriver {
	t.Helper()
	s := startStore(t)
	return &storeUsage{s: s, variant: s.product("Usage Tee", 2000, "", "", nil), quotes: map[string]usageQuote{}}
}

// storeUsage drives the usage scenario through a running store: the code rule is created on the
// Admin API, every command is one browser checking out on the Storefront with cash on delivery,
// a replay resubmits from the same browser (the cart answers the order it already became), and
// cancelling is the Admin order cancel. Live redemptions are read from commerce.discount_redemptions.
type storeUsage struct {
	s       *store
	variant int64
	mu      sync.Mutex
	quotes  map[string]usageQuote
}

type usageQuote struct {
	buyer   *shopper
	total   int64
	cookies map[string]string
}

func (d *storeUsage) CreateLimitedCode(_ context.Context, code string, limit int) error {
	id, revision, err := d.s.rule(map[string]any{"title": "Ten for ten", "method": "code", "usage_limit": limit,
		"definition": map[string]any{"version": 1, "action": map[string]any{"kind": "percent", "basis_points": 1000}}})
	if err != nil {
		return err
	}
	return d.s.adminCall("POST", fmt.Sprintf("discount-rules/%d/codes", id), map[string]any{"revision": revision, "code": code}, nil)
}

// lostClaim lists the refusals that mean the order was not placed with the code.
var lostClaim = map[string]bool{"discount_unavailable": true, "coupon_invalid": true, "coupon_not_applicable": true}

var errCouponRefused = errors.New("coupon refused")

func (d *storeUsage) Quote(_ context.Context, cmd CheckoutCommand) error {
	b := d.s.shopper()
	if err := b.must("POST", "cart/items", map[string]any{"id": d.variant, "quantity": 1}, nil); err != nil {
		return err
	}
	code, raw := b.call("POST", "cart/coupons", map[string]any{"code": cmd.Code}, nil)
	if code != http.StatusOK {
		if lostClaim[refusalCode(raw)] {
			return fmt.Errorf("%s: %w (%s)", cmd.Key, errCouponRefused, refusalCode(raw))
		}
		return fmt.Errorf("apply %s: %d %s", cmd.Code, code, raw)
	}
	cart, err := b.address(cmd.Email)
	if err != nil {
		return err
	}
	if cart.DiscountTotal == 0 {
		return fmt.Errorf("%s: cart quotes no discount with %s applied", cmd.Key, cmd.Code)
	}
	d.mu.Lock()
	d.quotes[cmd.Key] = usageQuote{buyer: b, total: cart.Total, cookies: b.snapshot()}
	d.mu.Unlock()
	return nil
}

func (d *storeUsage) Checkout(ctx context.Context, cmd CheckoutCommand) (CheckoutOutcome, error) {
	d.mu.Lock()
	quote, ok := d.quotes[cmd.Key]
	d.mu.Unlock()
	if !ok {
		// Only the two late buyers price their carts after the race.
		if err := d.Quote(ctx, cmd); err != nil {
			if errors.Is(err, errCouponRefused) {
				return CheckoutOutcome{}, nil
			}
			return CheckoutOutcome{}, err
		}
		d.mu.Lock()
		quote = d.quotes[cmd.Key]
		d.mu.Unlock()
	}
	b := quote.buyer
	b.restore(quote.cookies)
	order, refusal, err := b.submit(cmd.Email, quote.total)
	switch {
	case err != nil:
		return CheckoutOutcome{}, err
	case lostClaim[refusal]:
		return CheckoutOutcome{}, nil
	case refusal == "total_changed":
		// The code ran out between quoting and submitting: the store requotes without it.
		var cart cartView
		if err := b.must("GET", "cart", nil, &cart); err != nil {
			return CheckoutOutcome{}, err
		}
		if cart.DiscountTotal != 0 {
			return CheckoutOutcome{}, fmt.Errorf("%s: total changed while the code still applies (%+v)", cmd.Key, cart)
		}
		return CheckoutOutcome{}, nil
	case refusal != "":
		return CheckoutOutcome{}, fmt.Errorf("%s: checkout refused with %s", cmd.Key, refusal)
	}
	var claimed int
	if err := d.s.scalar(&claimed, `SELECT count(*) FROM commerce.discount_redemptions WHERE order_id = $1::bigint`, order.ID); err != nil {
		return CheckoutOutcome{}, err
	}
	return CheckoutOutcome{OrderID: order.ID, Redeemed: claimed > 0}, nil
}

func (d *storeUsage) Cancel(_ context.Context, orderID string) error {
	var order struct {
		Version string `json:"version"`
	}
	if err := d.s.adminCall("GET", "orders/"+orderID+"/operations", nil, &order); err != nil {
		return err
	}
	err := d.s.adminCall("POST", "orders/"+orderID+"/cancel", map[string]any{"key": uuid.NewString(), "expected_version": order.Version, "restock": false, "notify_customer": false}, nil)
	if err != nil && strings.Contains(err.Error(), " 409 ") {
		// A second cancel of a cancelled order is refused; the scenario checks it released nothing.
		return nil
	}
	return err
}

func (d *storeUsage) Redemptions(_ context.Context, code string) (int, error) {
	var n int
	err := d.s.scalar(&n, `SELECT count(*) FROM commerce.discount_redemptions r JOIN commerce.discount_codes c ON c.id = r.code_id
	        WHERE c.code = $1 AND r.status = 'claimed'`, code)
	return n, err
}

// The first redemption must not consume a slot while another buyer is still
// obtaining a quote. Otherwise the test races pricing instead of checkout.
type quoteFirstUsage struct {
	*fakeUsage
	quoted sync.Map
}

func (d *quoteFirstUsage) Quote(_ context.Context, cmd CheckoutCommand) error {
	d.quoted.Store(cmd.Key, true)
	return nil
}

func (d *quoteFirstUsage) Checkout(ctx context.Context, cmd CheckoutCommand) (CheckoutOutcome, error) {
	for i := range usageBuyers {
		if _, ok := d.quoted.Load(fmt.Sprintf("race-%02d", i)); !ok {
			return CheckoutOutcome{}, errors.New("submitted before all buyers had quotes")
		}
	}
	return d.fakeUsage.Checkout(ctx, cmd)
}

func TestUsageScenarioQuotesBeforeSubmitting(t *testing.T) {
	if err := runUsageScenario(t.Context(), &quoteFirstUsage{fakeUsage: newFakeUsage(fakeUsageFaults{})}); err != nil {
		t.Fatal(err)
	}
}
