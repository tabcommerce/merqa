package cart

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	paytest "tabcommerce.io/api/testdata/checkout"
	jobtest "tabcommerce.io/jobs/testdata/checkout"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/wake"
)

type workerTransport struct {
	addr      string
	interrupt func(string)
}

func (tr workerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.URL.Scheme = "http"
	r.URL.Host = tr.addr
	r.Host = tr.addr
	r.Header.Del("Authorization")
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && strings.HasSuffix(r.URL.Path, "/confirm") {
		tr.interrupt("confirm")
	}
	return resp, err
}

func paymentProcess(t *testing.T, db *pgxpool.Pool, stage string, in workerProcessConfig) {
	jobs := netip.MustParseAddrPort(in.Jobs)
	peer := netip.MustParseAddrPort(in.Peer)
	if !jobs.Addr().IsLoopback() || !peer.Addr().IsLoopback() {
		t.Fatal("loopback required")
	}
	interrupt := func(at string) {
		if stage == at {
			os.Exit(7)
		}
	}
	scheduler := wake.New(40 * time.Millisecond)
	if err := paytest.RenewalScheduler(db, jobs, in.Key, workerTransport{peer.String(), interrupt}, interrupt, scheduler); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatal("payment process did not finish", err)
			}
			return
		case <-ticker.C:
			var paid bool
			if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM commerce.purchase_cycles WHERE cycle=2 AND status='paid')
 AND NOT EXISTS(SELECT FROM commerce.purchase_cycles WHERE cycle=2 AND status NOT IN ('paid','blocked'))`).Scan(&paid); err != nil {
				t.Fatal(err)
			}
			if paid {
				cancel()
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				return
			}
		}
	}
}

type renewalPeer struct {
	t *testing.T
	sync.Mutex
	first              bool
	decline, cancelled bool
	binding            string
	created, confirmed int
}

func (p *renewalPeer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.Lock()
	defer p.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/v1/customers":
		if !p.first {
			p.t.Error("renewal created a customer")
		}
		fmt.Fprint(w, `{"id":"cus_one","object":"customer","livemode":false}`)
		return
	case "/v1/account":
		fmt.Fprint(w, `{"id":"acct_fixture","object":"account"}`)
		return
	case "/v1/payment_methods/pm_first":
		fmt.Fprint(w, `{"id":"pm_first","customer":"cus_one","object":"payment_method","livemode":false,"type":"card"}`)
		return
	case "/v1/payment_intents":
		p.created++
		p.binding = r.PostFormValue("metadata[merqa_attempt]")
		if p.binding == "" || r.PostFormValue("amount") != "1400" || r.PostFormValue("customer") != "cus_one" || r.PostFormValue("confirm") != "" {
			p.t.Error("incorrect purchase intent")
		}
	case "/v1/payment_intents/pi_renew":
	case "/v1/payment_intents/pi_renew/cancel":
		p.cancelled = true
	case "/v1/payment_intents/pi_renew/confirm":
		p.confirmed++
		if r.PostFormValue("payment_method") != "pm_first" || (r.PostFormValue("off_session") == "true") == p.first {
			p.t.Error("incorrect recurring card")
		}
	default:
		p.t.Errorf("unexpected Stripe request %s", r.URL.Path)
		http.Error(w, "unknown", 404)
		return
	}
	status, received, method := "requires_payment_method", 0, ""
	if p.cancelled {
		status = "canceled"
	} else if p.confirmed > 0 && !p.decline {
		status, received, method = "succeeded", 1400, "pm_first"
	}
	future := ""
	if p.first {
		future = "off_session"
	}
	fmt.Fprintf(w, `{"id":"pi_renew","object":"payment_intent","status":%q,"livemode":false,"amount":1400,"amount_received":%d,"currency":"usd","payment_method_types":["card"],"confirmation_method":"manual","capture_method":"automatic","customer":"cus_one","setup_future_usage":%q,"payment_method":%q,"metadata":{"merqa_attempt":%q}`, status, received, future, method, p.binding)
	if p.confirmed > 0 && p.decline && !p.cancelled {
		fmt.Fprint(w, `,"last_payment_error":{"code":"card_declined","payment_method":{"id":"pm_first"}}`)
	}
	fmt.Fprint(w, "}")
}

func (s workerShop) pay(stages ...string) {
	t := s.T
	t.Helper()
	db := roletest.Committed(t, s.DB, "../../../../../db/roles/payments.sql", "renewpay_")
	s.Role = workerRole(t, db)
	peer := &renewalPeer{t: t}
	provider := httptest.NewServer(peer)
	defer provider.Close()
	jobs := httptest.NewServer(jobtest.Jobs(s.jobs))
	defer jobs.Close()
	s.Key = s.publicKey()
	s.Jobs = strings.TrimPrefix(jobs.URL, "http://")
	s.Peer = strings.TrimPrefix(provider.URL, "http://")
	for _, stage := range stages {
		s.run(stage)
		// The same durable lease is recorded in the command and the ledger.
		s.Exec(`UPDATE commerce.checkout_commands SET lease_until=now()-interval '1 minute' WHERE state='claimed';
  UPDATE commerce.checkout_attempts SET ledger_checkpoint=jsonb_set(ledger_checkpoint,'{Work,Until}',to_jsonb(now()-interval '1 minute'))`)
	}
	s.run("pay", "pay")
	peer.Lock()
	defer peer.Unlock()
	if peer.created != 1 || peer.confirmed != 1 {
		t.Fatalf("created %d confirmed %d", peer.created, peer.confirmed)
	}
	s.expect(1, "orders WHERE order_state='processing' AND funds_state='paid' AND stock_state='reduced'")
	s.expect(1, "payment_captures WHERE payment_reference='pi_renew' AND captured_minor=1400")
	s.expect(1, "checkout_attempts WHERE eligibility='eligible'")
	s.expect(1, "order_operation_receipts WHERE action='checkout.settle_paid'")
	s.expect(1, "stock_balances WHERE quantity=0")
	s.expect(1, "stock_movements WHERE reference_kind='order' AND delta=-1")
	s.expect(0, "stock_holds")
	s.expect(1, "purchase_cycles WHERE cycle=2 AND status='paid'")
}
