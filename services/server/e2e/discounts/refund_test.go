package discounts

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/domain/commerce/pricing/proptest"
)

// RefundLine is one placed order line: what it paid (net plus tax, minor units) and its units.
type RefundLine struct {
	ID       int64
	Quantity int64
	Paid     int64
}

// RefundState is what the store has recorded for one line after a refund: the money given back
// on it and, per rule, the discount allocated to it and the part of that attributed back.
type RefundState struct {
	RefundedPaid int64
	Allocated    map[int64]int64
	Attributed   map[int64]int64
}

// RefundDriver is what the refund scenario needs from a running store.
type RefundDriver interface {
	// PlaceDiscounted places an order on which several rules each allocate to several lines.
	PlaceDiscounted(ctx context.Context) (order string, lines []RefundLine, err error)
	// Refund records one refund of amount (minor units) returning the given units per line.
	Refund(ctx context.Context, order string, items map[int64]int64, amount int64) error
	// State reads every line's recorded refund state, by line ID.
	State(ctx context.Context, order string) (map[int64]RefundState, error)
}

// refundRuns is how many step sequences the scenario refunds, each on a fresh order.
const refundRuns = 6

// runRefundScenario: property ⑧ and INV-D2-REFUND end to end. Each run refunds one order in
// generated steps of whole units, paying each line's cumulative share of what it paid rounded
// down (the last unit pays the remainder). After every step: no line is refunded past what it
// paid; per rule, the attributed discount never goes down and never passes the allocation; a
// line's attributed discount is never ahead of its money (attributed × paid ≤ allocated ×
// refunded); a line whose every unit came back has its whole allocation back
// (property ⑧ per line). The run ends with the whole order refunded: every allocation is
// attributed back in full (INV-D2-REFUND).
func runRefundScenario(ctx context.Context, d RefundDriver, seed int64) error {
	for run := range int64(refundRuns) {
		r := proptest.NewRand(seed + run)
		order, lines, err := d.PlaceDiscounted(ctx)
		if err != nil {
			return fmt.Errorf("run %d: place order: %w", run, err)
		}
		cart := proptest.Cart{Currency: "USD"}
		for i, l := range lines {
			cart.Lines = append(cart.Lines, proptest.Line{Index: i, Quantity: l.Quantity})
		}
		steps := proptest.GenRefundSteps(r, cart, true)
		returned := make([]int64, len(lines))
		before := map[int64]RefundState{}
		for n, step := range steps {
			l := lines[step.Line]
			amount := l.Paid*(returned[step.Line]+step.Quantity)/l.Quantity - l.Paid*returned[step.Line]/l.Quantity
			returned[step.Line] += step.Quantity
			if err := d.Refund(ctx, order, map[int64]int64{l.ID: step.Quantity}, amount); err != nil {
				return fmt.Errorf("run %d step %d (%d of line %d): %w", run, n, step.Quantity, step.Line, err)
			}
			after, err := d.State(ctx, order)
			if err != nil {
				return fmt.Errorf("run %d step %d: read state: %w", run, n, err)
			}
			for i, l := range lines {
				if err := checkRefundedLine(l, returned[i] == l.Quantity, before[l.ID], after[l.ID]); err != nil {
					return fmt.Errorf("run %d step %d (%v): line %d: %w", run, n, steps[:n+1], i, err)
				}
			}
			before = after
		}
		for i, l := range lines {
			for rule, allocated := range before[l.ID].Allocated {
				if got := before[l.ID].Attributed[rule]; got != allocated {
					return fmt.Errorf("run %d: order refunded in full, line %d rule %d attributes %d of %d back", run, i, rule, got, allocated)
				}
			}
		}
	}
	return nil
}

// A fully returned line must have its entire discount attributed back.
func checkRefundedLine(l RefundLine, whole bool, before, after RefundState) error {
	if after.RefundedPaid > l.Paid || whole && after.RefundedPaid != l.Paid {
		return fmt.Errorf("refunded %d of %d paid", after.RefundedPaid, l.Paid)
	}
	var allocated, attributed int64
	for rule, a := range after.Allocated {
		got := after.Attributed[rule]
		if got < before.Attributed[rule] || got > a {
			return fmt.Errorf("rule %d attributes %d back (was %d) of %d allocated", rule, got, before.Attributed[rule], a)
		}
		if whole && got != a {
			return fmt.Errorf("every unit returned (%d of %d paid refunded), rule %d attributes %d of %d back", after.RefundedPaid, l.Paid, rule, got, a)
		}
		allocated, attributed = allocated+a, attributed+got
	}
	if attributed*l.Paid > allocated*after.RefundedPaid {
		return fmt.Errorf("attributes %d of %d discount back for %d of %d paid: ahead of the money", attributed, allocated, after.RefundedPaid, l.Paid)
	}
	return nil
}

// CASE-D8-PROP-REFUND, end to end (property ⑧ and INV-D2-REFUND through the Admin refund).
func TestPartialRefundsEndToEnd(t *testing.T) {
	cfg := proptest.FromEnv(t, refundRuns)
	t.Run("fake", func(t *testing.T) {
		if err := runRefundScenario(t.Context(), newFakeRefunds(fakeRefundFaults{}), cfg.Seed); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("rejects", func(t *testing.T) {
		for name, f := range map[string]fakeRefundFaults{
			"attribution floored per step": {perStep: true},
			"attribution rounded up":       {roundUp: true},
			"money not capped at paid":     {overpay: true},
		} {
			if err := runRefundScenario(t.Context(), newFakeRefunds(f), proptest.DefaultSeed); err == nil {
				t.Errorf("%s: scenario passed a faulty store", name)
			} else {
				t.Logf("%s: %v", name, err)
			}
		}
	})
	t.Run("store/every-unit", func(t *testing.T) {
		if err := runRefundScenario(t.Context(), realRefundDriver(t), cfg.Seed); err != nil {
			t.Fatal(err)
		}
	})
}

type fakeRefundFaults struct{ perStep, roundUp, overpay bool }

// fakeRefunds is an in-memory order book: one fixed order shape, money recorded as given and
// discounts attributed back as the cumulative share of the line's refunded money, rounded down and
// spread over the rules by largest remainder. perStep floors each step's share instead (the sum
// drifts short); roundUp rounds the share up; overpay records a whole-unit price per unit.
type fakeRefunds struct {
	faults fakeRefundFaults
	orders [][]RefundLine
	states []map[int64]RefundState
}

func newFakeRefunds(f fakeRefundFaults) *fakeRefunds { return &fakeRefunds{faults: f} }

var fakeShape = []struct {
	qty, paid int64
	alloc     []int64
}{{3, 1000, []int64{101, 37}}, {7, 2999, []int64{350, 0, 13}}, {5, 7, []int64{2}}}

func (d *fakeRefunds) PlaceDiscounted(context.Context) (string, []RefundLine, error) {
	n := len(d.orders)
	var lines []RefundLine
	state := map[int64]RefundState{}
	for i, s := range fakeShape {
		id := int64(n*10 + i + 1)
		lines = append(lines, RefundLine{ID: id, Quantity: s.qty, Paid: s.paid})
		st := RefundState{Allocated: map[int64]int64{}, Attributed: map[int64]int64{}}
		for rule, a := range s.alloc {
			st.Allocated[int64(rule+1)] = a
		}
		state[id] = st
	}
	d.orders, d.states = append(d.orders, lines), append(d.states, state)
	return fmt.Sprint(n), lines, nil
}

func (d *fakeRefunds) Refund(_ context.Context, order string, items map[int64]int64, amount int64) error {
	var n int
	fmt.Sscan(order, &n)
	for id, qty := range items {
		var line RefundLine
		for _, l := range d.orders[n] {
			if l.ID == id {
				line = l
			}
		}
		st := d.states[n][id]
		step := amount
		if d.faults.overpay {
			step = (line.Paid + line.Quantity - 1) / line.Quantity * qty
		}
		st.RefundedPaid += step
		rules := make([]int64, 0, len(st.Allocated))
		var bases []int64
		var total int64
		for rule := int64(1); rule <= int64(len(st.Allocated)); rule++ {
			rules = append(rules, rule)
			bases = append(bases, st.Allocated[rule]-st.Attributed[rule])
			total += st.Allocated[rule]
		}
		var done int64
		for _, rule := range rules {
			done += st.Attributed[rule]
		}
		var target int64
		switch {
		case d.faults.perStep:
			target = done + total*step/line.Paid
		case d.faults.roundUp:
			target = (total*st.RefundedPaid + line.Paid - 1) / line.Paid
		default:
			target = total * st.RefundedPaid / line.Paid
		}
		target = min(max(target, done), total)
		cuts, err := proptest.LargestRemainder(target-done, bases)
		if err != nil {
			return err
		}
		for i, rule := range rules {
			st.Attributed[rule] += cuts[i]
		}
		d.states[n][id] = st
	}
	return nil
}

func (d *fakeRefunds) State(_ context.Context, order string) (map[int64]RefundState, error) {
	var n int
	fmt.Sscan(order, &n)
	out := map[int64]RefundState{}
	for id, st := range d.states[n] {
		c := RefundState{RefundedPaid: st.RefundedPaid, Allocated: map[int64]int64{}, Attributed: map[int64]int64{}}
		for k, v := range st.Allocated {
			c.Allocated[k] = v
		}
		for k, v := range st.Attributed {
			c.Attributed[k] = v
		}
		out[id] = c
	}
	return out, nil
}

func realRefundDriver(t *testing.T) RefundDriver {
	t.Helper()
	s := startStore(t)
	s.exec(`INSERT INTO commerce.tax_rates(country_code, state_code, tax_class, name, rate, priority, compound, shipping, position)
	        VALUES ('US', '', 'reduced', 'reduced', 8.25, 1, false, false, 0)`)
	d := &storeRefunds{s: s}
	d.variants = []struct {
		variant, qty int64
	}{
		{s.product("Refund Mug", 1999, "acme", "reduced", []string{"sale"}), 3},
		{s.product("Refund Cap", 333, "globex", "", []string{"sale", "summer"}), 7},
		{s.product("Refund Pin", 7, "acme", "reduced", nil), 5},
	}
	for _, draft := range []map[string]any{
		{"title": "Twelve and a half off", "priority": 2, "definition": map[string]any{"version": 1, "action": map[string]any{"kind": "percent", "basis_points": 1250}}},
		{"title": "Sale fixed", "priority": 1, "definition": map[string]any{"version": 1, "action": map[string]any{"kind": "fixed", "amount_minor": 777},
			"condition": map[string]any{"kind": "all", "children": []map[string]any{condition("product_tag", "any", "sale")}}}},
		{"title": "Acme third", "definition": map[string]any{"version": 1, "action": map[string]any{"kind": "percent", "basis_points": 333},
			"condition": map[string]any{"kind": "all", "children": []map[string]any{condition("vendor", "any", "acme")}}}},
	} {
		draft["method"] = "automatic"
		if _, _, err := s.rule(draft); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// storeRefunds places orders on the Storefront (cash on delivery), marks them paid and refunds
// them on the Admin API as an offline refund, and reads order_lines and
// commerce.order_discount_allocations back. Three automatic rules stack on three lines with
// odd quantities and an 8.25% rate, so shares and allocations leave remainders.
type storeRefunds struct {
	s        *store
	variants []struct{ variant, qty int64 }
	placed   int
}

func (d *storeRefunds) PlaceDiscounted(context.Context) (string, []RefundLine, error) {
	b := d.s.shopper()
	for _, v := range d.variants {
		if err := b.must("POST", "cart/items", map[string]any{"id": v.variant, "quantity": v.qty}, nil); err != nil {
			return "", nil, err
		}
	}
	d.placed++
	email := fmt.Sprintf("refund%d@example.test", d.placed)
	cart, err := b.address(email)
	if err != nil {
		return "", nil, err
	}
	if len(cart.Discounts) < 2 {
		return "", nil, fmt.Errorf("cart applies %d rules, the scenario needs them stacked: %+v", len(cart.Discounts), cart.Discounts)
	}
	order, refusal, err := b.submit(email, cart.Total)
	if err != nil || refusal != "" {
		return "", nil, fmt.Errorf("place order: %v %s", err, refusal)
	}
	if err := d.operate(order.ID, "mark-paid", map[string]any{}); err != nil {
		return "", nil, err
	}
	rows, err := d.s.db.Query(context.Background(), `SELECT id, quantity, round((total_net + total_tax) * 100)::bigint FROM commerce.order_lines WHERE order_id = $1::bigint ORDER BY id`, order.ID)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	var lines []RefundLine
	for rows.Next() {
		var l RefundLine
		if err := rows.Scan(&l.ID, &l.Quantity, &l.Paid); err != nil {
			return "", nil, err
		}
		lines = append(lines, l)
	}
	return order.ID, lines, rows.Err()
}

// operate runs a versioned order operation with a fresh key at the order's current version.
func (d *storeRefunds) operate(order, path string, body map[string]any) error {
	var ops struct {
		Version string `json:"version"`
	}
	if err := d.s.adminCall("GET", "orders/"+order+"/operations", nil, &ops); err != nil {
		return err
	}
	body["key"], body["expected_version"] = uuid.NewString(), ops.Version
	return d.s.adminCall("POST", "orders/"+order+"/"+path, body, nil)
}

func (d *storeRefunds) Refund(_ context.Context, order string, items map[int64]int64, amount int64) error {
	var lines []map[string]any
	for id, qty := range items {
		lines = append(lines, map[string]any{"id": id, "quantity": qty})
	}
	return d.s.adminCall("POST", "orders/"+order+"/refunds", map[string]any{
		"amount": fmt.Sprintf("%d.%02d", amount/100, amount%100), "items": lines, "restock": false, "refund_payment": false,
		"idempotency_key": strings.ReplaceAll(uuid.NewString(), "-", ""),
	}, nil)
}

func (d *storeRefunds) State(_ context.Context, order string) (map[int64]RefundState, error) {
	rows, err := d.s.db.Query(context.Background(), `SELECT l.id, round((coalesce(l.refunded_net, 0) + coalesce(l.refunded_tax, 0)) * 100)::bigint,
	        a.discount_id, a.amount_minor, a.refunded_minor
	        FROM commerce.order_line_sales l JOIN commerce.order_discount_allocations a ON a.order_line_id = l.id WHERE l.order_id = $1::bigint`, order)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]RefundState{}
	for rows.Next() {
		var line, refunded, rule, amount, attributed int64
		if err := rows.Scan(&line, &refunded, &rule, &amount, &attributed); err != nil {
			return nil, err
		}
		st, ok := out[line]
		if !ok {
			st = RefundState{RefundedPaid: refunded, Allocated: map[int64]int64{}, Attributed: map[int64]int64{}}
		}
		st.Allocated[rule], st.Attributed[rule] = amount, attributed
		out[line] = st
	}
	return out, rows.Err()
}
