package paymentledger

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/testdata/nativeorder"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	provider "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
)

func captureFixture(t *testing.T) (*pgxpool.Pool, RefundRequest) {
	t.Helper()
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	receipt := uuid.New()
	_, err := db.Exec(ctx, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,original_lines) VALUES($1,'woo-old:3','purchase',2,1,'stripe','test',$2,1,'pi_1','USD',1088,51,'{"42":{"quantity":2,"net":1000,"taxes":{"7":70,"9":18}}}')`, receipt, "acct_"+store.String())
	if err != nil {
		t.Fatal(err)
	}
	nativeorder.At(t, db, store, 51, 1)
	return db, RefundRequest{Store: store, Receipt: receipt, Actor: uuid.New(), Command: uuid.New(), Currency: "USD", Lines: map[string]Allocation{"42": {Quantity: 1, Net: 600, Taxes: map[int64]int64{7: 35, 9: 9}}}}
}

func TestRefundIntentRequiresFreshAdminSignature(t *testing.T) {
	db, r := captureFixture(t)
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	for _, tc := range []struct {
		audience string
		issued   int64
		sign     bool
		want     error
	}{
		{refundAudience, now, false, ErrAdminDenied},
		{"merqa-payments:jobs:recheck", now, true, ErrAdminDenied},
		{refundAudience, now - 61, true, ErrAdminDenied},
		{refundAudience, now + 120, true, ErrAdminDenied},
		{refundAudience, now + 30, true, ErrAdminDenied},
		// The signer's clock may run a few seconds ahead of PostgreSQL's.
		{refundAudience, now + 3, true, nil},
		{refundAudience, now, true, nil},
	} {
		body, err := json.Marshal(adminIntent{tc.audience, tc.issued, r})
		if err != nil {
			t.Fatal(err)
		}
		var sig []byte
		if tc.sign {
			sig = ed25519.Sign(private, body)
		}
		b, err := ClaimSignedRefund(t.Context(), db, public, sig, body)
		if !errors.Is(err, tc.want) || (err == nil && (b.Amount != 644 || b.State != "pending")) {
			t.Fatalf("admin admission: balance=%+v err=%v want=%v", b, err, tc.want)
		}
	}
}

func TestRefundIntentCommitsRecheck(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	if _, err := ClaimRefund(ctx, db, r); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "DELETE FROM commerce.payment_outbox WHERE business_key=$1", "refund:"+r.Command.String()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := ClaimRefund(ctx, db, r); err != nil {
			t.Fatal(err)
		}
	}
	var body []byte
	var digest string
	var event uuid.UUID
	rows, err := db.Query(ctx, `SELECT event_id,body,digest FROM commerce.payment_outbox WHERE topic='payment.recheck' AND business_key=$1`, "refund:"+r.Command.String())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() || rows.Scan(&event, &body, &digest) != nil || rows.Next() || rows.Err() != nil {
		t.Fatal("replay did not retain one recheck")
	}
	var f struct {
		Store    uuid.UUID `json:"store_id"`
		ID       uuid.UUID
		Type     string
		Resource map[string]string
	}
	h := sha256.Sum256(body)
	if json.Unmarshal(body, &f) != nil || digest != hex.EncodeToString(h[:]) || f.Store != r.Store || f.ID != event || f.Type != "payment.recheck" || f.Resource["id"] != "purchase" || f.Resource["kind"] != "checkout" {
		t.Fatal("unbound recheck")
	}
	// A durable fact with the next business key but no matching command is a
	// conflict, not permission to commit a new command without its wakeup.
	r.Command = uuid.New()
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_outbox SET business_key=$1 WHERE event_id=$2`, "refund:"+r.Command.String(), event); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_refunds SET state='failed',refund_reference='re_failed'`); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimRefund(ctx, db, r); err == nil {
		t.Fatal("committed despite conflicting outbox fact")
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.payment_refunds WHERE command_id=$1`, r.Command).Scan(&n); err != nil || n != 0 {
		t.Fatalf("refund intent survived aborted outbox: %d %v", n, err)
	}
}

func TestConcurrentRefundBalance(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	winners := make(chan RefundRequest, 2)
	for range 2 {
		req := r
		req.Command = uuid.New()
		wg.Go(func() {
			<-start
			_, err := ClaimRefund(ctx, db, req)
			if err == nil {
				winners <- req
			}
			errCh <- err
		})
	}
	close(start)
	wg.Wait()
	close(winners)
	close(errCh)
	if len(winners) != 1 {
		t.Fatalf("%d requests obtained the same balance", len(winners))
	}
	for err := range errCh {
		if err != nil && !errors.Is(err, ErrRefundConflict) {
			t.Fatal(err)
		}
	}
	winner := <-winners
	got, err := ClaimRefund(ctx, db, winner)
	if err != nil || got.Amount != 644 || got.PriorRefunded != 0 || got.State != "pending" {
		t.Fatalf("original claim: %+v %v", got, err)
	}
	read := provider.RefundObservation{Reference: "re_one", State: provider.RefundSucceeded, Amount: provider.Money{Minor: 644, Currency: "USD"}}
	for range 2 {
		if err := ObserveRefund(ctx, db, winner.Store, winner.Receipt, winner.Command, read); err != nil {
			t.Fatal(err)
		}
	}
	rest := winner
	rest.Command = uuid.New()
	rest.Lines = map[string]Allocation{"42": {Quantity: 1, Net: 400, Taxes: map[int64]int64{7: 35, 9: 9}}}
	if _, err := ClaimRefund(ctx, db, rest); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("next claim preceded native projection: %v", err)
	}
	for range 2 {
		if err := ProjectRefund(ctx, db, winner.Receipt, winner.Command, "re_one", 51, 43); err != nil {
			t.Fatal(err)
		}
	}
	if err := ProjectRefund(ctx, db, winner.Receipt, winner.Command, "re_one", 51, 44); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("changed Woo receipt: %v", err)
	}
	bad := rest
	bad.Lines = map[string]Allocation{"42": {Net: 200, Taxes: map[int64]int64{9: 10}}}
	if _, err := ClaimRefund(ctx, db, bad); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("over-refunded rate 9 within total: %v", err)
	}
	if got, err := ClaimRefund(ctx, db, rest); err != nil || got.Amount != 444 || got.PriorRefunded != 644 {
		t.Fatalf("remainder: %+v %v", got, err)
	}
	winner.Lines = map[string]Allocation{"42": {Net: 1}}
	if _, err = ClaimRefund(ctx, db, winner); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("changed intent: %v", err)
	}
}

func TestExternalRefundRecordOnly(t *testing.T) {
	db, r := captureFixture(t)
	r.ExternalReference = "bank_credit_1"
	ctx := t.Context()
	for range 2 {
		got, err := ClaimRefund(ctx, db, r)
		if err != nil || got.State != "confirmed" || got.Amount != 644 {
			t.Fatalf("external refund: %+v %v", got, err)
		}
	}
	if err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, nil); err != nil {
		t.Fatalf("record-only refund required a provider: %v", err)
	}
	if err := ObserveRefund(ctx, db, r.Store, r.Receipt, r.Command, provider.RefundObservation{Reference: r.ExternalReference, Amount: provider.Money{Minor: 644, Currency: "USD"}, State: provider.RefundSucceeded}); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("accepted a provider observation for a record-only command: %v", err)
	}
	if err := ProjectRefund(ctx, db, r.Receipt, r.Command, r.ExternalReference, 51, 79); err != nil {
		t.Fatal(err)
	}
	r.Command = uuid.New()
	r.Lines = map[string]Allocation{"42": {Net: 100}}
	if _, err := ClaimRefund(ctx, db, r); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("same bank reference counted twice: %v", err)
	}
	r.ExternalReference = "bank_credit_2"
	if _, err := ClaimRefund(ctx, db, r); err != nil {
		t.Fatal(err)
	}
	if err := ProjectRefund(ctx, db, r.Receipt, r.Command, r.ExternalReference, 51, 79); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("one native refund credited two bank records: %v", err)
	}
	if err := ProjectRefund(ctx, db, r.Receipt, r.Command, r.ExternalReference, 51, 80); err != nil {
		t.Fatal(err)
	}
}

func TestProjectedRefundCommitsOrderFact(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	r.ExternalReference = "bank_credit"
	if _, err := ClaimRefund(ctx, db, r); err != nil {
		t.Fatal(err)
	}
	project := func(order int64) error {
		return ProjectRefund(ctx, db, r.Receipt, r.Command, r.ExternalReference, order, 79)
	}
	if err := project(52); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("foreign parent: %v", err)
	}
	// Reserve the event key without a matching projection. Neither half of
	// the next transaction may commit when the immutable fact collides.
	key := "refund:" + r.Command.String()
	if _, err := db.Exec(ctx, `INSERT INTO commerce.payment_outbox(event_id,topic,business_key,body) VALUES($1,'order.refunded',$2,'{}')`, uuid.New(), key); err != nil {
		t.Fatal(err)
	}
	if err := project(51); err == nil {
		t.Fatal("acknowledged projection without its fact")
	}
	if got, err := ClaimRefund(ctx, db, r); err != nil || got.State != "confirmed" {
		t.Fatalf("projection survived abort: %+v %v", got, err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM commerce.payment_outbox WHERE topic='order.refunded'`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := project(51); err != nil {
			t.Fatal(err)
		}
	}
	if err := project(52); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("replay with changed order: %v", err)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.payment_outbox WHERE topic='order.refunded' AND convert_from(body,'UTF8')::jsonb=jsonb_build_object('id',event_id,'store_id',(SELECT store_id FROM public.store_identity),'type','order.refunded','version',1,'origin','platform','time',created_at,'resource',jsonb_build_object('kind','order','id','51','refund_id','79'))`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("verified order event count: %d %v", count, err)
	}
}

func TestOnlyBoundFailureReleasesRefundBalance(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	if _, err := ClaimRefund(ctx, db, r); err != nil {
		t.Fatal(err)
	}
	read := provider.RefundObservation{Reference: "re_original", State: provider.RefundPending, Amount: provider.Money{Currency: "USD", Minor: 644}}
	if err := ObserveRefund(ctx, db, r.Store, r.Receipt, r.Command, read); err != nil {
		t.Fatal(err)
	}
	other := r
	other.Command = uuid.New()
	for _, change := range []func(*uuid.UUID, *provider.RefundObservation){
		func(s *uuid.UUID, _ *provider.RefundObservation) { *s = uuid.New() },
		func(_ *uuid.UUID, o *provider.RefundObservation) { o.Reference = "re_other" },
		func(_ *uuid.UUID, o *provider.RefundObservation) { o.Amount.Minor++ },
		func(_ *uuid.UUID, o *provider.RefundObservation) { o.Amount.Currency = "EUR" },
		func(_ *uuid.UUID, o *provider.RefundObservation) { o.State = "unknown" },
	} {
		store, obs := r.Store, read
		obs.State = provider.RefundFailed
		change(&store, &obs)
		if err := ObserveRefund(ctx, db, store, r.Receipt, r.Command, obs); !errors.Is(err, ErrRefundConflict) {
			t.Fatalf("unbound result: %v", err)
		}
	}
	if _, err := ClaimRefund(ctx, db, other); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("ambiguous result released cash: %v", err)
	}
	read.State = provider.RefundFailed
	if err := ObserveRefund(ctx, db, r.Store, r.Receipt, r.Command, read); err != nil {
		t.Fatal(err)
	}
	read.State = provider.RefundSucceeded
	if err := ObserveRefund(ctx, db, r.Store, r.Receipt, r.Command, read); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("regressed terminal command: %v", err)
	}
	if balance, err := ClaimRefund(ctx, db, other); err != nil || balance.PriorRefunded != 0 {
		t.Fatalf("failed command consumed cash: %+v %v", balance, err)
	}
}

// A store that never had a Woo connection refunds against its own order: the
// refund waits for Jobs at the order's version as it is at each wake, Jobs'
// witness moves the receipt to the version it saw, and a second delivery of
// that witness leaves everything as it was.
func TestRefundVersionsAdvanceWithoutWoo(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	var connections int
	if err := db.QueryRow(ctx, `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&connections); err != nil || connections != 0 {
		t.Fatalf("fixture store has %d Woo connections: %v", connections, err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET currency_scale=2,order_version=4 WHERE id=$1`, r.Receipt); err != nil {
		t.Fatal(err)
	}
	nativeorder.At(t, db, r.Store, 51, 4)
	r.ExternalReference = "bank_credit"
	if b, err := ClaimRefund(ctx, db, r); err != nil || b.State != "confirmed" {
		t.Fatalf("claim: %+v %v", b, err)
	}
	type facts struct {
		Expected, Receipt, NativeRefund, Projected, Refunded int64
		State                                                string
	}
	read := func() (f facts) {
		t.Helper()
		if err := db.QueryRow(ctx, `SELECT coalesce(r.expected_version,0),c.order_version,coalesce(r.woo_refund_id,0),r.state,
 (SELECT count(*) FROM commerce.payment_refunds p WHERE p.receipt_id=r.receipt_id AND p.state='projected'),
 (SELECT count(*) FROM commerce.payment_outbox o WHERE o.topic='order.refunded')
 FROM commerce.payment_refunds r JOIN commerce.payment_captures c ON c.id=r.receipt_id WHERE r.command_id=$1`, r.Command).Scan(&f.Expected, &f.Receipt, &f.NativeRefund, &f.State, &f.Projected, &f.Refunded); err != nil {
			t.Fatal(err)
		}
		return f
	}
	if got := read(); got != (facts{Expected: 4, Receipt: 4, State: "confirmed"}) {
		t.Fatalf("confirmed refund did not take the order's version: %+v", got)
	}
	wake := func(witness *checkoutwire.RefundWitness) error {
		t.Helper()
		secret := uuid.NewString()
		var event uuid.UUID
		var digest string
		if err := db.QueryRow(ctx, `UPDATE commerce.payment_outbox SET state='working',job_id=1,due_at=now()+interval '1 minute',wake_hash=sha256(convert_to($2,'UTF8')) WHERE topic='payment.recheck' AND business_key=$1 RETURNING event_id,digest`, "refund:"+r.Command.String(), secret).Scan(&event, &digest); err != nil {
			t.Fatal(err)
		}
		return RecheckRefund(ctx, db, r.Store, event, digest, secret, witness, nil)
	}
	// Another write moves the order before Jobs gets to the refund.
	nativeorder.At(t, db, r.Store, 51, 6)
	if err := wake(nil); !errors.Is(err, provider.ErrUnknown) {
		t.Fatalf("refund resolved without Jobs' witness: %v", err)
	}
	if got := read(); got != (facts{Expected: 6, Receipt: 4, State: "confirmed"}) {
		t.Fatalf("refund kept a version the order has left: %+v", got)
	}
	// Jobs writes the refund at 6; the order is at 7 afterwards.
	nativeorder.At(t, db, r.Store, 51, 7)
	witness := checkoutwire.RefundWitness{Command: r.Command.String(), Order: 51, Refund: 79, Version: 7, ObservedVersion: 7, PriorRefundsSHA256: hex.EncodeToString(sha256.New().Sum(nil))}
	if err := wake(&witness); err != nil {
		t.Fatal(err)
	}
	after := facts{Expected: 6, Receipt: 7, NativeRefund: 79, Projected: 1, Refunded: 1, State: "projected"}
	if got := read(); got != after {
		t.Fatalf("witnessed refund: %+v, want %+v", got, after)
	}
	// The same witness again, then one that counts this refund among the earlier
	// ones and saw an older order: neither may move anything.
	_ = wake(&witness)
	earlier := sha256.Sum256([]byte("79"))
	witness.Version, witness.ObservedVersion, witness.PriorRefundsSHA256 = 5, 5, hex.EncodeToString(earlier[:])
	_ = wake(&witness)
	if got := read(); got != after {
		t.Fatalf("replayed witness changed the ledger: %+v, want %+v", got, after)
	}
}

func TestRefundReferenceScopedToProviderAccount(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	post := func(id uuid.UUID) error {
		_, err := db.Exec(ctx, `INSERT INTO commerce.payment_refunds(receipt_id,command_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference)
 VALUES($1,gen_random_uuid(),gen_random_uuid(),sha256('intent'),1,0,'{}','online','confirmed','re_1')`, id)
		return err
	}
	if err := post(r.Receipt); err != nil {
		t.Fatal(err)
	}
	for _, same := range []bool{true, false} {
		id := uuid.New()
		_, err := db.Exec(ctx, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor)
 SELECT $2,source,$2::uuid::text,quote_revision,attempt_id,provider,mode,CASE WHEN $3 THEN merchant ELSE 'other' END,connection_generation,$2::uuid::text,currency,captured_minor
 FROM commerce.payment_captures WHERE id=$1`, r.Receipt, id, same)
		if err != nil {
			t.Fatal(err)
		}
		err = post(id)
		var pg *pgconn.PgError
		if (same && (!errors.As(err, &pg) || pg.ConstraintName != "refund_account_reference")) || (!same && err != nil) {
			t.Fatalf("same account %t: %v", same, err)
		}
	}
}

func TestSplitRefundRoundsPartialUnits(t *testing.T) {
	left := map[string]Allocation{"1": {Quantity: 2, Net: 3}}
	for _, want := range []int64{2, 1} {
		got, err := splitRefund(left, OrderAmount{Minor: want, Items: map[int64]int64{1: 1}})
		if err != nil || got["1"].Net != want || got["1"].Quantity != 1 {
			t.Fatalf("split %d: %v %v", want, got, err)
		}
		left["1"] = Allocation{Quantity: left["1"].Quantity - 1, Net: left["1"].Net - got["1"].Net}
	}
}

func TestAmountRefundSplitsRemainingReceiptAndShipping(t *testing.T) {
	left := map[string]Allocation{"1": {Quantity: 2, Net: 6, Taxes: map[int64]int64{2: 2}}, "shipping:1": {Net: 2}}
	for _, tc := range []struct {
		amount             int64
		shipping           bool
		net, tax, delivery int64
	}{
		{10, false, 6, 2, 2}, {4, false, 2, 1, 1}, {2, true, 0, 0, 2},
	} {
		got, err := splitRefund(left, OrderAmount{Minor: tc.amount, Shipping: tc.shipping})
		if err != nil || got["1"].Net != tc.net || got["1"].Taxes[2] != tc.tax || got["shipping:1"].Net != tc.delivery {
			t.Fatalf("split %v: %v %v", tc, got, err)
		}
	}
}

func TestSplitRefundPreservesPreparedPartialUnits(t *testing.T) {
	left := map[string]Allocation{"9": {Quantity: 2, Net: 5, Taxes: map[int64]int64{7: 1}}}
	request := OrderAmount{Minor: 3, Items: map[int64]int64{9: 1}}
	// The other split is affordable but differs from what was prepared.
	request.Expected = map[string]Allocation{"9": {Quantity: 1, Net: 2, Taxes: map[int64]int64{7: 1}}}
	if _, err := splitRefund(left, request); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("accepted a different prepared net/tax split: %v", err)
	}
	for i, want := range []Allocation{
		{Quantity: 1, Net: 3, Taxes: map[int64]int64{}},
		{Quantity: 1, Net: 2, Taxes: map[int64]int64{7: 1}},
	} {
		request.Expected = map[string]Allocation{"9": want}
		got, err := splitRefund(left, request)
		if err != nil {
			t.Fatalf("refund %d: %v", i, err)
		}
		if n, err := allocate(left, got, 6-3*int64(i)); err != nil || n != 3 {
			t.Fatalf("refund %d charged %d: %v", i, n, err)
		}
	}
	if l := left["9"]; l.Quantity != 0 || l.Net != 0 || l.Taxes[7] != 0 {
		t.Fatalf("residual balance %+v", l)
	}
}

func TestSplitRefundUsesOnlyRemainingRateBalances(t *testing.T) {
	left := map[string]Allocation{"9": {Quantity: 2, Net: 4, Taxes: map[int64]int64{7: 1, 8: 1}}}
	for i, rate := range []int64{7, 8} {
		request := OrderAmount{Minor: 3, Items: map[int64]int64{9: 1}, Expected: map[string]Allocation{"9": {Quantity: 1, Net: 2, Taxes: map[int64]int64{rate: 1}}}}
		got, err := splitRefund(left, request)
		if err != nil {
			t.Fatalf("refund %d: %v", i, err)
		}
		if _, err := allocate(left, got, 6-3*int64(i)); err != nil {
			t.Fatal(err)
		}
	}
}
