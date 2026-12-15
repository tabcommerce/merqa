package paymentledger

import (
	"errors"
	"tabcommerce.io/api/testdata/checkoutgrant"
	"tabcommerce.io/api/testdata/nativeorder"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	ledger "tabcommerce.io/domain/payments"
	"tabcommerce.io/platform/pgtest"
)

func TestFinancialAdmissionSerializesSourceAndRequiresProofDuringStoreAttack(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	now := time.Now()
	fixture := func(int) (CheckoutKey, uuid.UUID) {
		t.Helper()
		checkout, _ := nativeorder.Place(t, db, store, "USD", "10.00")
		a := CheckoutIntent{Store: store, Checkout: checkout, Revision: 1, Attempt: 1, Source: "original", Generation: 1, Quote: []byte(`{}`), Inventory: []byte(`{}`), Change: uuid.New(), Prepare: uuid.New(), AbandonAt: now.Add(time.Hour), Provider: "stripe", Mode: "test", Merchant: "merchant", ConnectionGeneration: 1}
		checkoutgrant.Select(t, db, &a)
		if err := BeginCheckout(ctx, db, a); err != nil {
			t.Fatal(err)
		}
		id := uuid.New()
		_, err := db.Exec(ctx, `INSERT INTO commerce.checkout_commands(checkout_id,quote_revision,attempt_id,command_id,operation,semantic_digest,expected_version,actor,state,lease_id,lease_until)
  VALUES($1,1,1,$2,'charge',sha256('charge'),2,'payments','claimed',gen_random_uuid(),now()+interval '1 minute')`, a.Checkout, id)
		if err != nil {
			t.Fatal(err)
		}
		return CheckoutKey{store, a.Checkout, 1, 1}, id
	}
	type command struct {
		k  CheckoutKey
		id uuid.UUID
	}
	commands := make([]command, 12)
	for i := range commands {
		commands[i].k, commands[i].id = fixture(i)
	}
	admit := func(c command, source byte, verdict, mode string) error {
		d := CheckoutDriver{Admission: ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{source}, Verdict: verdict}, AdmissionExpires: now.Add(time.Minute)}
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return d.admitFinancial(ctx, ledgerdb.New(tx), c.k, c.id, mode, now, false) })
	}
	results := make(chan error, len(commands))
	for _, c := range commands {
		go func() { results <- admit(c, 1, "none", "test") }()
	}
	allowed := 0
	for range commands {
		err := <-results
		if err == nil {
			allowed++
		} else if !errors.Is(err, ledger.ErrPaymentRate) {
			t.Fatal(err)
		}
	}
	if allowed != 10 {
		t.Fatalf("concurrent financial commands admitted %d", allowed)
	}
	// Fifteen independently observed original declines from three sources put the
	// mode into attack and each five-decline source on cooldown.
	var testCommand command
	for i := range 15 {
		k, id := fixture(20 + i)
		if err := admit(command{k, id}, byte(2+i/5), "none", "test"); err != nil {
			t.Fatal(i, err)
		}
		if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return recordAdmissionOutcome(ctx, ledgerdb.New(tx), k, false) }); err != nil {
			t.Fatal(err)
		}
		testCommand = command{k, id}
	}
	k, id := fixture(51)
	next := command{k, id}
	if err := admit(next, 2, "verified", "test"); !errors.Is(err, ledger.ErrPaymentRate) {
		t.Fatal("verified proof bypassed source cooldown", err)
	}
	if err := admit(next, 9, "none", "test"); !errors.Is(err, ledger.ErrPaymentChallenge) {
		t.Fatal("active attack accepted no proof", err)
	}
	if err := admit(next, 9, "", "test"); err != nil {
		t.Fatal("first unsupported fallback", err)
	}
	k, id = fixture(52)
	next = command{k, id}
	if err := admit(next, 9, "", "test"); !errors.Is(err, ledger.ErrPaymentRate) {
		t.Fatal("fallback burst", err)
	}
	if err := admit(next, 9, "verified", "test"); err != nil {
		t.Fatal("verified payment failed", err)
	}
	k, id = fixture(53)
	if err := admit(command{k, id}, 2, "none", "live"); err != nil {
		t.Fatal("test mode blocked live", err)
	}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return recordAdmissionOutcome(ctx, ledgerdb.New(tx), testCommand.k, false) }); err != nil {
		t.Fatal(err)
	}
	var counted int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.checkout_commands WHERE admission_result='declined'`).Scan(&counted); err != nil || counted != 15 {
		t.Fatal(counted, err)
	}
	// A proven-unsent retry can re-use the provider command, but every
	// successful authorization must remain visible to the rate limit.
	for i := range 9 {
		err := admit(next, 9, "verified", "test")
		if i < 8 && err != nil || i == 8 && !errors.Is(err, ledger.ErrPaymentRate) {
			t.Fatal("same-command retry budget", i, err)
		}
	}
	// Mature online orders can trigger an attack without a definitive card decline.
	// The rejected command must roll back, but its store decision survives the cohort.
	for i := range 120 {
		_, cmd := fixture(100 + i)
		if _, err := db.Exec(ctx, `UPDATE commerce.checkout_commands SET admission_source=sha256('another'),admission_mode='live',admission_at=now()-interval '3 minutes' WHERE command_id=$1`, cmd); err != nil {
			t.Fatal(err)
		}
	}
	k, id = fixture(221)
	next = command{k, id}
	d := CheckoutDriver{DB: db}
	if err := d.keepAdmissionDenial(ctx, admit(next, 8, "none", "live")); !errors.Is(err, ledger.ErrPaymentChallenge) {
		t.Fatal("mature unpaid cohort did not stop payment", err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.checkout_commands SET admission_at=now()-interval '1 day' WHERE admission_mode='live'`); err != nil {
		t.Fatal(err)
	}
	if err := admit(next, 8, "none", "live"); !errors.Is(err, ledger.ErrPaymentChallenge) {
		t.Fatal("store attack disappeared with its cohort", err)
	}

}
