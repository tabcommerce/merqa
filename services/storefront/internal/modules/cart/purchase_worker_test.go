package cart

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	paytest "tabcommerce.io/api/testdata/checkout"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/domain/commerce/replenishment"
	ledger "tabcommerce.io/domain/payments"
	jobtest "tabcommerce.io/jobs/testdata/checkout"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

type workerProcessConfig struct {
	DSN, Role            string
	Key                  []byte
	Product              int64
	Shipping, Jobs, Peer string
}

type workerShop struct {
	shop
	workerProcessConfig
	jobs *pgxpool.Pool
}

func workerRole(t *testing.T, db *pgxpool.Pool) string {
	t.Helper()
	var role string
	if err := db.QueryRow(t.Context(), "SELECT current_user").Scan(&role); err != nil {
		t.Fatal(err)
	}
	return role
}

func newWorkerShop(t *testing.T, contracts int) workerShop {
	t.Helper()
	s := newShop(t)
	product := s.Product("Coffee", "coffee", "10")
	s.TrackProduct(product, 1)
	source := hex.EncodeToString(nativesource.OriginKey(s.ID))
	s.Exec(`INSERT INTO commerce.payment_grants(provider, mode, generation, source, merchant, sealed, checkout_publishable_key, checkout_selection)
 VALUES ('stripe','test',2,$1,'acct_fixture','fixture','pk_test_shop','selected')`, source)
	s.Exec("UPDATE commerce.purchase_settings SET charging=true,notices=true")
	dsn, err := pgtest.DSNFor(t)
	if err != nil {
		t.Fatal(err)
	}
	api := roletest.Committed(t, s.DB, "../../../../../db/roles/api.sql", "renewapi_")
	method := shippingMethod + strconv.FormatInt(s.ID64("SELECT id FROM shipping_options LIMIT 1"), 10)
	w := workerShop{shop: s, workerProcessConfig: workerProcessConfig{DSN: dsn, Role: workerRole(t, api), Product: product, Shipping: method}}
	w.run("publish")
	for i := range contracts {
		customer := s.customer
		if i > 0 {
			customer = s.Customer(fmt.Sprintf("buyer%d@example.test", i))
		}
		s.Exec(`INSERT INTO commerce.purchase_contracts(customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks,status,next_due_at)
 SELECT $1,id,1,1,'{"first_name":"Ada","last_name":"Lovelace","address_1":"1 Main St","city":"Austin","state":"TX","postcode":"73301","country":"US"}','America/New_York',current_date,'09:00',4,'active',now()+interval '95 hours' FROM commerce.purchase_plans`, customer)
	}
	s.Exec(`INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap)
 SELECT id,1,'terms','en_US',900,500,1400 FROM commerce.purchase_contracts;
 INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status)
 SELECT id,1,now()-interval '24 days',1,1,'paid' FROM commerce.purchase_contracts`)
	s.Exec(`INSERT INTO commerce.recurring_bindings(contract_id,authorization_version,source,merchant,mode,connection_generation,customer_ref,method_ref)
 SELECT id,1,$1,'acct_fixture','test',2,'cus_one','pm_first' FROM commerce.purchase_contracts`, source)
	w.jobs = roletest.Committed(t, s.DB, "../../../../../db/roles/jobs.sql", "renewjobs_")
	w.Role = workerRole(t, w.jobs)
	_, w.Key, err = ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func (s workerShop) publicKey() ed25519.PublicKey {
	return ed25519.PrivateKey(s.Key).Public().(ed25519.PublicKey)
}

// Stop at an actual process boundary so no deferred rollback or pool cleanup
// can complete a write that a restarted sweeper would otherwise have to recover.
func TestPurchaseWorkerProcess(t *testing.T) {
	stage := os.Getenv("MERQA_TEST_WORKER_STAGE")
	if stage == "" {
		return
	}
	var in workerProcessConfig
	if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(in.DSN)
	if err != nil {
		t.Fatal("invalid clone config")
	}
	cfg.ConnConfig.RuntimeParams["role"] = in.Role
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var actor string
	if err := db.QueryRow(t.Context(), "SELECT current_user").Scan(&actor); err != nil || actor != in.Role {
		t.Fatal("wrong worker role", err)
	}
	if in.Jobs != "" {
		paymentProcess(t, db, stage, in)
		return
	}
	var sensitive bool
	if err := db.QueryRow(t.Context(), `SELECT has_column_privilege(current_user,'commerce.payment_grants','sealed','SELECT')
 OR has_column_privilege(current_user,'commerce.recurring_bindings','method_ref','SELECT')`).Scan(&sensitive); err != nil || sensitive {
		t.Fatal("credential isolation", err)
	}
	if stage == "publish" {
		if err := paytest.PublishRenewalPlan(t.Context(), db, in.Product, in.Shipping); err != nil {
			t.Fatal(err)
		}
		return
	}
	w := jobtest.RenewalWorker{DB: db, Key: in.Key, Renewal: Renewal}
	w.Send = func(_ context.Context, n jobtest.RenewalNotice) (string, error) {
		if n.Kind != "" {
			fmt.Println("update", n.Kind, n.Reason)
			return "update-" + n.Key.String(), nil
		}
		if n.Quote.Total != 1400 || n.Quantity != 1 || n.Key == uuid.Nil {
			t.Fatal("incorrect notice")
		}
		fmt.Println("notice", n.Key)
		if stage == "lease" {
			os.Exit(7)
		}
		if stage == "reject" {
			return " ", nil
		}
		return "receipt-" + n.Key.String(), nil
	}
	if stage == "place" {
		w.Renewal = func(ctx context.Context, tx pgx.Tx, id uuid.UUID, cycle int32, place bool) (replenishment.Result, error) {
			r, err := Renewal(ctx, tx, id, cycle, place)
			if place && err == nil && r.Order != 0 {
				os.Exit(7)
			}
			return r, err
		}
	}
	if stage == "wake" {
		w.Wake = func(context.Context) { os.Exit(7) }
	}
	if stage == "updates" {
		if err := w.Updates(t.Context()); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := w.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (s workerShop) run(stages ...string) string {
	s.T.Helper()
	raw, err := json.Marshal(s.workerProcessConfig)
	if err != nil {
		s.T.Fatal(err)
	}
	var commands []*exec.Cmd
	for _, stage := range stages {
		cmd := exec.CommandContext(s.T.Context(), os.Args[0], "-test.run=^TestPurchaseWorkerProcess$")
		cmd.Env = []string{"MERQA_TEST_WORKER_STAGE=" + stage}
		cmd.Stdin = bytes.NewReader(raw)
		commands = append(commands, cmd)
	}
	output := make([]bytes.Buffer, len(commands))
	for i, cmd := range commands {
		cmd.Stdout = &output[i]
		cmd.Stderr = &output[i]
		if err := cmd.Start(); err != nil {
			s.T.Fatal(err)
		}
	}
	for i, cmd := range commands {
		err := cmd.Wait()
		var exit *exec.ExitError
		switch stages[i] {
		case "wake", "lease", "place", "reserve", "settle", "confirm":
			if !errors.As(err, &exit) || exit.ExitCode() != 7 {
				s.T.Errorf("expected interruption at %s: %v, %s", stages[i], err, output[i].String())
			}
		default:
			if err != nil {
				s.T.Errorf("%s: %v, %s", stages[i], err, output[i].String())
			}
		}
	}
	if s.T.Failed() {
		s.T.FailNow()
	}
	return output[0].String()
}

func (s workerShop) age(hours int) {
	s.Exec(`WITH moved AS (
 UPDATE commerce.purchase_cycles SET due_at=now()-$1*interval '1 hour',
 notice_at=notice_at-$1*interval '1 hour'-(due_at-now()),notice_deadline=now()-($1+72)*interval '1 hour',next_check_at=now()
 WHERE cycle>=2 AND status IN ('notified','blocked') RETURNING contract_id,due_at
 ) UPDATE commerce.purchase_contracts c SET next_due_at=m.due_at FROM moved m WHERE c.id=m.contract_id`, hours)
}

func (s workerShop) expect(n int64, query string) {
	s.T.Helper()
	if got := s.Count("SELECT count(*) FROM commerce." + query); got != n {
		s.T.Fatalf("%s: got %d, want %d", query, got, n)
	}
}

func TestPurchaseWorkerCrashRecovery(t *testing.T) {
	s := newWorkerShop(t, 1)
	first := s.run("lease")
	s.expect(1, "purchase_cycles WHERE cycle=2 AND status='scheduled' AND lease_id IS NOT NULL AND notice_receipt IS NULL")
	s.run("sweep")
	s.expect(0, "orders")
	s.Exec("UPDATE commerce.purchase_cycles SET lease_until=now()-interval '1 minute',next_check_at=now() WHERE cycle=2")
	if again := s.run("sweep"); !strings.HasPrefix(again, first) || !strings.HasPrefix(first, "notice ") {
		t.Fatalf("lost notice idempotency key: %q %q", first, again)
	}
	s.expect(1, "purchase_cycles WHERE cycle=2 AND status='notified' AND notice_receipt IS NOT NULL")
	s.age(0)
	s.run("place")
	s.expect(0, "orders")
	s.expect(0, "stock_holds")
	s.run("wake")
	s.run("sweep", "sweep")
	s.expect(1, "orders")
	s.expect(1, "purchase_cycles WHERE cycle=2 AND status='pending'")
	var id uuid.UUID
	var due time.Time
	var intent, quote []byte
	var order int64
	if err := s.DB.QueryRow(t.Context(), "SELECT contract_id,intent,quote,due_at,order_id FROM commerce.purchase_cycles WHERE cycle=2").Scan(&id, &intent, &quote, &due, &order); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.VerifyRenewal(s.publicKey(), intent, id, 2, 1, 1, order, quote, due); err != nil {
		t.Fatal(err)
	}
	s.pay("reserve", "confirm", "settle")
	s.run("sweep", "sweep")
	s.expect(1, "purchase_contracts WHERE status='active' AND next_due_at BETWEEN now()+interval '27 days' AND now()+interval '29 days'")
	s.expect(1, "orders")
}

func TestPurchaseWorkerStockRace(t *testing.T) {
	s := newWorkerShop(t, 2)
	s.run("sweep")
	s.expect(2, "purchase_cycles WHERE cycle=2 AND status='notified'")
	s.age(0)
	s.run("sweep", "sweep")
	s.pay()
	s.expect(1, "orders WHERE stock_state='stock_shortfall' AND funds_state='unpaid'")
	s.expect(2, "order_operation_receipts WHERE action='checkout.prepare'")
	s.expect(1, "purchase_cycles WHERE cycle=2 AND status='blocked' AND block_reason='shortage' AND next_check_at=due_at+interval '24 hours' AND admitted_at IS NULL")
	s.expect(1, "purchase_contracts WHERE status='active' AND block_reason='shortage'")
	s.expect(1, "purchase_events WHERE kind='attention' AND reason='shortage'")
	s.age(25)
	s.run("sweep")
	s.expect(1, "purchase_cycles WHERE status='blocked' AND next_check_at=due_at+interval '72 hours'")
	s.age(73)
	s.run("sweep")
	s.expect(1, "purchase_cycles WHERE status='skipped' AND block_reason='shortage'")
	s.expect(1, "payment_captures")
	s.expect(1, "purchase_attempts")
}

func TestPurchaseWorkerShortage(t *testing.T) {
	for _, restock := range []bool{true, false} {
		t.Run(fmt.Sprintf("restock=%t", restock), func(t *testing.T) {
			s := newWorkerShop(t, 1)
			s.run("sweep")
			s.Balance(s.Product, 1, 0)
			s.age(0)
			s.run("sweep")
			s.expect(1, "purchase_cycles WHERE cycle=2 AND status='blocked' AND block_reason='shortage' AND next_check_at=due_at+interval '24 hours'")
			if restock {
				s.Balance(s.Product, 1, 1)
			}
			s.age(25)
			s.run("sweep")
			if restock {
				s.expect(1, "purchase_cycles WHERE cycle=2 AND status='blocked' AND block_reason='stock_available'")
			} else {
				s.expect(1, "purchase_cycles WHERE cycle=2 AND status='blocked' AND block_reason='shortage'")
			}
			if restock {
				if msg := s.run("updates"); !strings.Contains(msg, "update attention stock_available") {
					t.Fatalf("missing restock notification: %s", msg)
				}
				if msg := s.run("updates"); strings.Contains(msg, "stock_available") {
					t.Fatal("duplicate restock mail")
				}
			}
			s.age(73)
			s.run("sweep")
			s.expect(1, "purchase_cycles WHERE cycle=2 AND status='skipped'")
			s.expect(1, "purchase_contracts WHERE status='active' AND next_due_at>now()")
			if !restock {
				s.Exec("UPDATE commerce.purchase_contracts SET next_due_at=now()+interval '95 hours'")
				s.run("sweep")
				s.age(25)
				s.run("sweep")
				s.age(73)
				s.run("sweep")
				s.expect(1, "purchase_cycles WHERE cycle=3 AND status='skipped'")
				s.expect(1, "purchase_contracts WHERE status='paused' AND block_reason='shortage' AND next_due_at IS NULL")
			}
			s.expect(0, "orders")
			s.expect(0, "stock_holds")
			s.expect(0, "checkout_attempts")
		})
	}
}

func TestPurchaseWorkerNoticeRecovery(t *testing.T) {
	for _, tc := range []struct{ name, reason string }{
		{"missing_receipt", "notice_failed"},
		{"suppressed", "notice_suppressed"},
		{"bounce_after_receipt", "notice_suppressed"},
		{"late", "notice_late"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newWorkerShop(t, 1)
			var first string
			switch tc.name {
			case "missing_receipt":
				first = s.run("reject")
				s.expect(1, "purchase_cycles WHERE cycle=2 AND notice_receipt IS NULL")
			case "late":
				s.Exec("UPDATE commerce.purchase_contracts SET next_due_at=now()+interval '71 hours'")
				s.run("sweep")
			case "suppressed":
				s.Exec("INSERT INTO email_suppressions(address,reason) VALUES('ada@example.test','complained')")
				s.run("sweep")
			case "bounce_after_receipt":
				first = s.run("sweep")
				s.expect(1, "purchase_cycles WHERE cycle=2 AND notice_receipt IS NOT NULL")
				s.Exec("INSERT INTO email_suppressions(address,reason) VALUES('ada@example.test','bounced')")
				s.age(0)
				s.run("sweep")
			}
			s.expect(1, "purchase_cycles WHERE cycle=2 AND status='blocked' AND block_reason='"+tc.reason+"'")
			s.age(0)
			s.run("sweep", "sweep")
			s.expect(0, "orders")
			// Restoring delivery alone cannot revive a stale notice.
			s.Exec("DELETE FROM email_suppressions WHERE address='ada@example.test'")
			s.run("sweep")
			s.expect(0, "orders")
			s.resumeNotice(first)
		})
	}
}

func (s workerShop) resumeNotice(first string) {
	t := s.T
	t.Helper()
	sf := service(roletest.Committed(t, s.DB, "../../../../../db/roles/storefront.sql", "renewsf_"), s.ID, s.customer)
	var id uuid.UUID
	var version int64
	var today time.Time
	if err := s.DB.QueryRow(t.Context(), "SELECT id,version,now() FROM commerce.purchase_contracts").Scan(&id, &version, &today); err != nil {
		t.Fatal(err)
	}
	v := s.visit("")
	v.Customer = "ada"
	resume := func(date time.Time) error {
		_, err := sf.ChangePurchase(t.Context(), v, id, PurchaseAction{Action: "resume", Version: version, Date: date.Format(time.DateOnly)})
		return err
	}
	if err := resume(today.Add(24 * time.Hour)); !errors.Is(err, errPurchaseInvalid) {
		t.Fatal("did not reject short notice", err)
	}
	if err := resume(today.Add(5 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	s.expect(1, "purchase_cycles WHERE cycle=2 AND status='skipped' AND block_reason='resumed'")
	s.Exec("UPDATE commerce.purchase_contracts SET next_due_at=now()+interval '95 hours'")
	if next := s.run("sweep"); !strings.Contains(next, "notice ") || next == first {
		t.Fatal("stale notice key reused")
	}
	s.expect(1, "purchase_cycles WHERE cycle=3 AND status='notified' AND notice_receipt IS NOT NULL AND due_at-notice_at>=interval '72 hours'")
	s.expect(0, "orders")
}
