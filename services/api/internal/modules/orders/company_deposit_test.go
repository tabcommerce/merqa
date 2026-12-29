package orders

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/commerce/business"
)

func TestCompanyDepositSettlement(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	s.exec(`UPDATE commerce.orders SET business_purchase='{"location_id":"71","terms":30,"deposit_percent":25,"deposit_amount":"5.95","balance_amount":"17.85"}' WHERE id=$1`, id)
	event := uuid.New()
	s.exec(`INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
 VALUES($1,$2,'order.conversion','pending','{"marketing_consent":true}')`, id, event)
	conversions := func() int {
		return s.count(`SELECT count(*) FROM watermill_platform_events WHERE uuid=$1 AND payload::jsonb->>'type'='order.conversion'`, event.String())
	}
	ops := func() Operations {
		t.Helper()
		o, err := s.svc.Operations(ctx, s.actor.StoreID, id)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	assertPayment := func(want string) {
		t.Helper()
		annotations, err := s.svc.Annotations(ctx, s.actor.StoreID, id)
		if err != nil || annotations.Payment != want {
			t.Fatalf("annotations payment %s, want %s: %v", annotations.Payment, want, err)
		}
		page, err := s.svc.Workspace(ctx, s.actor.StoreID, WorkspaceQuery{Payment: want, Page: 1, PerPage: 10})
		if err != nil || len(page.Items) != 1 || page.Items[0].Payment != want {
			t.Fatalf("workspace payment %s: %+v %v", want, page.Items, err)
		}
	}
	assertPayment("unpaid")
	initial := ops()
	if !initial.CanReceiveDeposit || initial.CanReturnDeposit || initial.CanMarkPaid || initial.Total != "23.80" {
		t.Fatal(initial)
	}
	receive := OperationInput{Key: uuid.NewString(), ExpectedVersion: initial.Version}
	_, err := s.svc.Operate(ctx, s.actor, id, "mark-paid", "", receive)
	refused(t, err, 409, "not_payable")

	// Two requests carrying the same intent must share a single receipt and note.
	results := make(chan error, 2)
	for range 2 {
		go func() {
			out, err := s.svc.Operate(ctx, s.actor, id, "deposit-receive", "", receive)
			if err == nil && out.Status != "saved" {
				err = ErrOperationInvalid
			}
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if s.count(`SELECT count(*) FROM commerce.order_notes WHERE order_id=$1 AND kind='company_deposit_received' AND params->>'amount'='5.95' AND NOT customer_visible`, id) != 1 ||
		s.count(`SELECT count(*) FROM commerce.orders WHERE id=$1 AND total_amount=23.80 AND funds_state='unpaid' AND paid_at IS NULL AND business_purchase->>'deposit_received'='true'`, id) != 1 {
		t.Fatal("deposit must leave the original total and unpaid status intact")
	}
	if conversions() != 0 {
		t.Fatal("deposit prematurely completed the purchase conversion")
	}
	assertPayment("partially_paid")
	held := ops()
	if held.CanCancel || held.CanReceiveDeposit || !held.CanReturnDeposit || !held.CanMarkPaid || held.CanRefund || held.Version == initial.Version {
		t.Fatal(held)
	}
	_, err = s.svc.Operate(ctx, s.actor, id, "deposit-return", "", receive)
	refused(t, err, 409, "idempotency_conflict")
	_, err = s.svc.Operate(ctx, s.actor, id, "deposit-return", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: initial.Version})
	refused(t, err, 409, "edit_conflict")
	_, err = s.svc.Operate(ctx, s.actor, id, "deposit-receive", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: held.Version})
	refused(t, err, 409, "not_payable")
	_, err = s.svc.SetStatus(ctx, s.actor, id, "cancelled")
	refused(t, err, 409, "order_paid")
	_, err = s.svc.Operate(ctx, s.actor, id, "cancel", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: held.Version, Cancel: &CancelOptions{Restock: true}})
	refused(t, err, 409, "order_paid")
	if s.balance(s.shirt, 12) != 7 || s.version(id) != held.Version {
		t.Fatal("refused cancellation changed the order")
	}
	s.paid(id)
	assertPayment("paid")
	if conversions() != 1 {
		t.Fatal("settlement must complete the conversion once")
	}
	if paid := ops(); paid.CanReturnDeposit || paid.CanReceiveDeposit || paid.CanMarkPaid || !paid.CanRefund {
		t.Fatal(paid)
	}
	if s.count(`SELECT count(*) FROM commerce.order_notes WHERE order_id=$1 AND kind='company_balance_received' AND params->>'amount'='17.85'`, id) != 1 ||
		s.count(`SELECT count(*) FROM commerce.orders WHERE id=$1 AND total_amount=23.80 AND funds_state='paid' AND paid_at IS NOT NULL`, id) != 1 {
		t.Fatal("balance did not settle the original order")
	}
	_, err = s.svc.Operate(ctx, s.actor, id, "deposit-return", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id)})
	refused(t, err, 409, "not_payable")
	if !slices.Contains(s.audit.actions(), "order.deposit_receive") {
		t.Fatal(s.audit.actions())
	}
}

func TestCompanyDepositReturn(t *testing.T) {
	s := newShop(t)
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	ctx := t.Context()
	act := func(action string) (OperationOutcome, error) {
		return s.svc.Operate(ctx, s.actor, id, action, "", OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id)})
	}
	_, err := act("deposit-receive")
	refused(t, err, 409, "not_payable")
	s.exec(`UPDATE commerce.orders SET order_state='checkout-draft',business_purchase='{"location_id":"71","terms":30,"deposit_percent":25,"deposit_amount":"5.95","balance_amount":"17.85"}' WHERE id=$1`, id)
	for _, a := range []string{"deposit-receive", "mark-paid"} {
		_, err = act(a)
		refused(t, err, 409, "not_payable")
	}
	s.exec(`UPDATE commerce.orders SET order_state='pending',payment_method='merqa_stripe' WHERE id=$1`, id)
	_, err = act("deposit-receive")
	refused(t, err, 409, "not_payable")
	s.exec(`UPDATE commerce.orders SET payment_method='company_terms' WHERE id=$1`, id)
	for _, a := range []string{"deposit-receive", "deposit-return"} {
		out, err := act(a)
		if err != nil || out.Status != "saved" {
			t.Fatalf("%s: %+v %v", a, out, err)
		}
		if recheck, err := s.svc.Operate(ctx, s.actor, id, "recheck", "", OperationInput{Key: out.Key}); err != nil || recheck != out {
			t.Fatalf("%s: %+v %v", a, recheck, err)
		}
	}
	_, err = act("mark-paid")
	refused(t, err, 409, "not_payable")
	if _, err = s.svc.SetStatus(ctx, s.actor, id, "cancelled"); err != nil {
		t.Fatal(err)
	}
	if s.balance(s.shirt, 12) != 8 || s.count(`SELECT count(*) FROM commerce.order_notes WHERE order_id=$1 AND kind='company_deposit_returned'`, id) != 1 || !slices.Contains(s.audit.actions(), "order.deposit_return") {
		t.Fatal("returned deposit did not permit a normal cancellation")
	}
}

func TestUnsplitCompanyDepositAllowsFullPayment(t *testing.T) {
	p := business.BusinessPurchase{LocationID: "71", Terms: 30, DepositPercent: 25}
	p.FreezeDeposit(500, 0, 2)
	var o record
	o.BusinessPurchase = p.Encode()
	o.OrderState, o.FundsState, o.TotalAmount = "pending", "unpaid", "5.00"
	if got := o.paymentActions(); got != (paymentActions{markPaid: true}) {
		t.Fatalf("expected full payment only, got %+v", got)
	}
}
