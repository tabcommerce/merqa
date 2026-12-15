package customers

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"strings"
	"tabcommerce.io/platform/eventbus"
	"testing"
)

func TestNativeCustomerWritePublishesInTransaction(t *testing.T) {
	h := newHarness(t)
	const email = "guest@example.test"
	h.order(h.store, order{email: email, country: "fr", total: "10.00", paid: true, at: "2026-02-01T10:00:00Z"})
	var topic, id string
	reject := false
	stop := errors.New("fail admission")
	h.svc.deps.CustomerHook = func(_ context.Context, _ pgx.Tx, _ uuid.UUID, raw []byte) error {
		var e struct{ ID, Type string }
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		id, topic = e.ID, e.Type
		if strings.Contains(string(raw), email) {
			t.Fatal("event leaked email")
		}
		if reject {
			return stop
		}
		return nil
	}
	save := func(note string) error {
		record, err := h.svc.Get(h.ctx, h.store, email)
		if err != nil {
			return err
		}
		_, err = h.svc.Annotate(h.ctx, h.actor, email, note, nil, record.Version)
		return err
	}
	for _, expected := range []string{"customer.created", "customer.updated"} {
		if err := save(expected); err != nil || topic != expected {
			t.Fatal(expected, topic, err)
		}
		got, err := eventbus.Messages(h.ctx, h.db, eventbus.Topic, []string{id})
		if err != nil || len(got) != 1 {
			t.Fatal("missing committed event", err)
		}
	}
	reject = true
	if !errors.Is(save("must roll back"), stop) {
		t.Fatal("hook refusal lost")
	}
	got, err := h.svc.Get(h.ctx, h.store, email)
	if err != nil || got.Note != "customer.updated" {
		t.Fatal("customer mutation survived failed admission", err)
	}
}
