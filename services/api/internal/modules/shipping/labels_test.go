package shipping

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"tabcommerce.io/platform/sealedbox"
	labels "tabcommerce.io/platform/shippinglabels"
)

type fakeCarrier struct {
	shipment labels.Shipment
	labels.Provider
	buys   atomic.Int32
	voids  atomic.Int32
	reject bool
	atBuy  func()
}

func (f *fakeCarrier) ValidateKey(_ context.Context, _, key string) *labels.Problem {
	if key == "bad" {
		return &labels.Problem{Status: 422, Code: "invalid_api_key"}
	}
	return nil
}

func (f *fakeCarrier) Quote(_ context.Context, _ string, shipment labels.Shipment, r *labels.Receipt) *labels.Problem {
	f.shipment = shipment
	r.Rates = []labels.Rate{{ID: "rate", Carrier: "USPS", Service: "Priority", Amount: "2.49", Currency: "USD"}}
	return nil
}

func (f *fakeCarrier) Buy(_ context.Context, _ string, r *labels.Receipt) {
	f.buys.Add(1)
	if f.atBuy != nil {
		f.atBuy()
	}
	r.State = "purchased"
	r.TransactionID = "tx1"
}

func (f *fakeCarrier) Void(_ context.Context, _ string, r *labels.Receipt) {
	f.voids.Add(1)
	if f.reject {
		r.State = "purchased"
		r.Reason = "refund_rejected"
		return
	}
	r.State = "voided"
}

func labelHarness(t *testing.T) (*harness, *LabelService, *fakeCarrier) {
	t.Helper()
	h := bareHarness(t)
	key, e := sealedbox.GenerateKey()
	if e != nil {
		t.Fatal(e)
	}
	s := NewLabelService(h.db, key)
	f := &fakeCarrier{}
	s.adapters["shippo"] = f
	s.adapters["sendcloud"] = f
	_, e = s.Configure(h.ctx, "shippo", &ProviderCredentials{APIKey: "private-key"})
	if e != nil {
		t.Fatal(e)
	}
	h.exec("INSERT INTO commerce.store_settings(base_country,base_address,base_city) VALUES ('US','1 Pine','Boston')")
	h.exec(`INSERT INTO commerce.orders(id,shipping_address) VALUES (10,'{"country":"US","address_1":"2 Pine","city":"Boston"}')`)
	h.exec("INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax) VALUES(901,10,2,20,0)")
	return h, s, f
}

func quoteForTest(t *testing.T, s *LabelService) BuyInput {
	t.Helper()
	in := RatesInput{Provider: "shippo", Parcel: LabelParcel{WeightGrams: 100, LengthMM: 10, WidthMM: 10, HeightMM: 10}}
	rates, e := s.Rates(t.Context(), 10, in)
	if e != nil || len(rates) != 1 || rates[0].AmountMinor != 249 {
		t.Fatalf("quote %v %v", rates, e)
	}
	return BuyInput{RatesInput: in, RateID: rates[0].RateID, IdempotencyKey: "intent"}
}

func TestConcurrentPurchaseBuysOnce(t *testing.T) {
	_, s, f := labelHarness(t)
	in := quoteForTest(t, s)
	var wg sync.WaitGroup
	ids := make(chan string, 8)
	for range 8 {
		wg.Go(func() {
			l, e := s.Purchase(t.Context(), 10, in)
			if e != nil {
				t.Error(e)
				return
			}
			ids <- l.ID
		})
	}
	wg.Wait()
	close(ids)
	var id string
	for got := range ids {
		if id != "" && id != got {
			t.Errorf("different rows %s %s", id, got)
		}
		id = got
	}
	if f.buys.Load() != 1 {
		t.Errorf("carrier calls %d", f.buys.Load())
	}
}

func TestProviderCalledOutsideTransaction(t *testing.T) {
	h, s, f := labelHarness(t)
	in := quoteForTest(t, s)
	f.atBuy = func() {
		var pending, held, locked, scheduled bool
		e := h.db.QueryRow(h.ctx, `SELECT EXISTS(SELECT FROM commerce.shipping_labels WHERE status='requested'),EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database() AND state='idle in transaction' AND pid<>pg_backend_pid()),
 EXISTS(SELECT FROM pg_locks WHERE locktype='advisory' AND database=(SELECT oid FROM pg_database WHERE datname=current_database()) AND pid<>pg_backend_pid()),
 EXISTS(SELECT FROM river_job WHERE kind='shipping_label_reconcile' AND state='scheduled')`).Scan(&pending, &held, &locked, &scheduled)
		if e != nil || !pending || held || locked || !scheduled {
			t.Errorf("pending %t open transaction %t advisory lock %t recovery scheduled %t %v", pending, held, locked, scheduled, e)
		}
	}
	if _, err := s.Purchase(h.ctx, 10, in); err != nil {
		t.Fatal(err)
	}
}

func TestVoidTransitions(t *testing.T) {
	h, s, f := labelHarness(t)
	l, e := s.Purchase(h.ctx, 10, quoteForTest(t, s))
	if e != nil {
		t.Fatal(e)
	}
	id := int64(1)
	f.reject = true
	got, e := s.Void(h.ctx, id)
	if e != nil || got.Status != "purchased" || got.Failure == nil {
		t.Fatalf("refusal %+v %v, original %+v", got, e, l)
	}
	f.reject = false
	for range 2 {
		got, e = s.Void(h.ctx, id)
		if e != nil || got.Status != "voided" {
			t.Fatalf("void %+v %v", got, e)
		}
	}
	if f.voids.Load() != 2 {
		t.Fatal("replayed cancellation")
	}
}

func TestPurchaseRefusesChangedParcelAndTamperedRate(t *testing.T) {
	h, s, f := labelHarness(t)
	in := quoteForTest(t, s)
	in.Parcel.WeightGrams++
	if _, err := s.Purchase(h.ctx, 10, in); err == nil {
		t.Fatal("accepted different parcel")
	}
	in = quoteForTest(t, s)
	in.RateID += "x"
	if _, err := s.Purchase(h.ctx, 10, in); err == nil {
		t.Fatal("accepted altered rate")
	}
	if f.buys.Load() != 0 {
		t.Fatal("called carrier for invalid intent")
	}
}

func TestVoidRequiresOriginalConnection(t *testing.T) {
	h, s, f := labelHarness(t)
	l, err := s.Purchase(h.ctx, 10, quoteForTest(t, s))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Configure(h.ctx, "shippo", &ProviderCredentials{APIKey: "different-account"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := strconv.ParseInt(l.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Void(h.ctx, id); err == nil || f.voids.Load() != 0 {
		t.Fatal("voided under a different account")
	}
	rows, err := s.ListLabels(h.ctx, 10)
	if err != nil || len(rows) != 1 || rows[0].Status != "purchased" {
		t.Fatalf("lost original receipt %+v %v", rows, err)
	}
}
