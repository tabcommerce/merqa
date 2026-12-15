package inventoryops

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
)

func refusal(err error) (int, string) {
	var e *adminerr.Error
	if !errors.As(err, &e) {
		return 0, ""
	}
	return e.Status, e.Code
}

// Applies that arrive together are taken one at a time: one request applies once however often it is
// sent, and of several requests made from the same review only the first applies.
func TestConcurrentAppliesTakeTurns(t *testing.T) {
	f := newNativeStock(t)
	ctx := t.Context()
	tee := f.product("Tee", "TEE-8", 5)
	f.location(1)
	actor, version := audit.Actor{StoreID: f.store}, f.read(tee).Version
	together := func(apply func(i int) error) (applied, conflicts int) {
		t.Helper()
		results := make(chan error, 6)
		for i := range cap(results) {
			go func() { results <- apply(i) }()
		}
		for range cap(results) {
			var conflict *adminerr.ConflictError
			switch err := <-results; {
			case err == nil:
				applied++
			case errors.As(err, &conflict):
				conflicts++
			default:
				t.Error(err)
			}
		}
		return applied, conflicts
	}
	key, body := uuid.NewString(), Mutation{ExpectedVersion: version, LocationID: 1, Quantity: units(2), Direction: "assign"}
	if _, err := f.svc.Request(ctx, actor, "prepare", actionAllocate, tee, key, nil); err != nil {
		t.Fatal(err)
	}
	if applied, _ := together(func(int) error {
		_, err := f.svc.Request(ctx, actor, "apply", actionAllocate, tee, key, &body)
		return err
	}); applied != 6 {
		t.Fatalf("%d of 6 sends of one request answered applied", applied)
	}
	if got := f.sellable(tee); !maps.Equal(got, map[int64]int64{0: 3, 1: 2}) {
		t.Fatalf("one request moved %v", got)
	}
	version = f.read(tee).Version
	if applied, conflicts := together(func(i int) error {
		_, err := f.request(actionCount, tee, uuid.NewString(), Mutation{ExpectedVersion: version, LocationID: 1, Quantity: units(10 + i)})
		return err
	}); applied != 1 || conflicts != 5 {
		t.Fatalf("%d applied and %d conflicted of 6 counts from one review", applied, conflicts)
	}
	if n := f.count(`SELECT count(*) FROM commerce.stock_commands WHERE true`); n != 2 {
		t.Fatalf("%d commands", n)
	}
}

// An apply that was refused wrote nothing: its audit event carries the refusal. A transaction that was
// cut off carries the cancellation, which the audit log records as unknown. An expired request is never
// applied.
func TestApplyAuditTellsRefusedFromUnknown(t *testing.T) {
	f := newNativeStock(t)
	ctx := t.Context()
	tee := f.product("Tee", "TEE-5", 5)
	f.location(1)
	var recorded []error
	f.svc = New(Deps{DB: f.DB, Record: func(_ context.Context, _ audit.Actor, w audit.Write, err error) {
		if w.Action != "inventory.stock_count" || w.ResourceType != "inventory_request" || w.Request != nil {
			t.Errorf("audit write %+v", w)
		}
		recorded = append(recorded, err)
	}})
	actor, version := audit.Actor{StoreID: f.store}, f.read(tee).Version
	key := uuid.NewString()
	body := Mutation{ExpectedVersion: "stale", LocationID: 1, Quantity: units(3), Reason: "count"}
	var conflict *adminerr.ConflictError
	if _, err := f.request(actionCount, tee, key, body); !errors.As(err, &conflict) || len(recorded) != 1 || !errors.As(recorded[0], &conflict) {
		t.Fatalf("stale apply: %v, recorded %v", err, recorded)
	}
	body.ExpectedVersion = version
	cut, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := f.svc.Request(cut, actor, "apply", actionCount, tee, key, &body); err == nil || len(recorded) != 2 || !errors.Is(recorded[1], context.Canceled) {
		t.Fatalf("cut-off apply: %v, recorded %v", err, recorded)
	}
	if got, err := f.svc.Request(ctx, actor, "apply", actionCount, tee, key, &body); err != nil || got.State != "applied" || len(recorded) != 3 || recorded[2] != nil {
		t.Fatalf("apply: %+v, %v, recorded %v", got, err, recorded)
	}

	late := uuid.NewString()
	if _, err := f.svc.Request(ctx, actor, "prepare", actionCount, tee, late, nil); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE commerce.inventory_operation_receipts SET expires_at=now()-interval '1 second' WHERE request_id=$1`, late)
	body = Mutation{ExpectedVersion: f.read(tee).Version, LocationID: 1, Quantity: units(9), Reason: "count"}
	if got, err := f.svc.Request(ctx, actor, "apply", actionCount, tee, late, &body); err != nil || got.State != "expired" || len(recorded) != 4 || recorded[3] == nil {
		t.Fatalf("expired apply: %+v, %v, recorded %v", got, err, recorded)
	}
	var receipt Receipt
	if err := f.svc.Read(ctx, f.store, "receipt", struct {
		Key string `json:"request_id"`
	}{late}, &receipt); err != nil || receipt.State != "expired" || receipt.Action != actionCount || receipt.TargetID != tee {
		t.Fatalf("expired receipt: %+v, %v", receipt, err)
	}
	if got := f.sellable(tee); !maps.Equal(got, map[int64]int64{0: 5, 1: 3}) {
		t.Fatalf("balances %v", got)
	}
}

// A request id belongs to the action and owner it was prepared for, on an owner whose stock can be written.
func TestStockRequestIdentity(t *testing.T) {
	f := newNativeStock(t)
	ctx := t.Context()
	tee := f.product("Tee", "TEE-6", 5)
	f.location(1)
	var untracked int64
	if err := f.root.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,status,product_kind) VALUES('Card','card','active','simple') RETURNING id`).Scan(&untracked); err != nil {
		t.Fatal(err)
	}
	actor := audit.Actor{StoreID: f.store}
	body := Mutation{ExpectedVersion: f.read(tee).Version, LocationID: 1, Quantity: units(2), Direction: "assign"}
	expect := func(step string, err error, status int, code string) {
		t.Helper()
		if gotStatus, gotCode := refusal(err); gotStatus != status || gotCode != code {
			t.Fatalf("%s: %v", step, err)
		}
	}
	key := uuid.NewString()
	_, err := f.svc.Request(ctx, actor, "apply", actionCount, tee, key, &body)
	expect("apply without prepare", err, 404, "not_found")
	_, err = f.svc.Request(ctx, actor, "prepare", actionCount, tee+1000, key, nil)
	expect("prepare for no product", err, 404, "not_found")
	_, err = f.svc.Request(ctx, actor, "prepare", actionCount, untracked, key, nil)
	expect("prepare for an untracked product", err, 409, "merqa_v2_stock_disabled")
	if got := f.read(untracked); !got.ReadOnly || got.Quantity != 0 || len(got.Balances) != 1 {
		t.Fatalf("untracked stock: %+v", got)
	}

	first, err := f.svc.Request(ctx, actor, "prepare", actionCount, tee, key, nil)
	if err != nil || first.State != "prepared" || first.RequestID != key || first.Action != actionCount || first.TargetID != tee || first.Deadline == 0 {
		t.Fatalf("prepare: %+v, %v", first, err)
	}
	if again, err := f.svc.Request(ctx, actor, "prepare", actionCount, tee, key, nil); err != nil || again != first {
		t.Fatalf("prepare again: %+v, %v", again, err)
	}
	_, err = f.svc.Request(ctx, actor, "prepare", actionAllocate, tee, key, nil)
	expect("prepare for another action", err, 409, "merqa_conflict")
	_, err = f.svc.Request(ctx, actor, "apply", actionAllocate, tee, key, &body)
	expect("apply as another action", err, 409, "merqa_conflict")
	_, err = f.svc.Request(ctx, actor, "apply", actionCount, untracked, key, &body)
	expect("apply to another owner", err, 409, "merqa_conflict")
	_, err = f.svc.Request(ctx, actor, "apply", actionAllocate, tee, key, &Mutation{LocationID: 1, Quantity: units(2)})
	expect("allocation without a direction", err, 422, "invalid_allocation")
	_, err = f.svc.Request(ctx, actor, "apply", actionCount, tee, key, &Mutation{Quantity: units(2)})
	expect("count without a location", err, 422, "invalid_count")
	same := Mutation{ExpectedVersion: body.ExpectedVersion, LocationID: 1, Quantity: units(0)}
	_, err = f.svc.Request(ctx, actor, "apply", actionCount, tee, key, &same)
	expect("count that changes nothing", err, 422, "unchanged_count")

	f.exec(`INSERT INTO commerce.store_settings(inventory_locked) VALUES(true)`)
	_, err = f.svc.Request(ctx, actor, "apply", actionCount, tee, key, &body)
	expect("apply while inventory is locked", err, 409, "merqa_inventory_locked")
	_, err = f.svc.Request(ctx, actor, "prepare", actionCount, tee, uuid.NewString(), nil)
	expect("prepare while inventory is locked", err, 409, "merqa_inventory_locked")
	if !f.read(tee).ReadOnly {
		t.Fatal("locked inventory reads as writable")
	}
	if got := f.sellable(tee); !maps.Equal(got, map[int64]int64{0: 5}) {
		t.Fatalf("balances %v", got)
	}
}

func TestDocumentsAreNotAvailable(t *testing.T) {
	s := New(Deps{})
	type documentPage Documents
	var page documentPage
	ctx := context.Background()
	actor := audit.Actor{StoreID: uuid.New()}
	if err := s.Read(ctx, actor.StoreID, "documents", struct{}{}, &page); err != nil || page.Items == nil || len(page.Items) != 0 || !page.ReadOnly {
		t.Fatalf("document list = %+v, err %v", page, err)
	}
	for _, action := range []string{"document.create", "document.transition"} {
		for _, phase := range []string{"prepare", "apply"} {
			_, err := s.Request(ctx, actor, phase, action, 1, uuid.NewString(), &Mutation{})
			if status, code := refusal(err); status != 422 || code != "inventory_document_unsupported" {
				t.Fatalf("%s %s: %v", action, phase, err)
			}
		}
	}
}
