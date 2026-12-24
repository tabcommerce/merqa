package appdelivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/support"
)

func TestSupportAlertDelivery(t *testing.T) {
	ctx := t.Context()
	w := newHooks(t)
	s := w.service(nil, true)
	inbox := support.New(w.db, t.TempDir())
	const secret = "support_test_signing_secret_12345"
	const topic = "support.alert"
	exec := func(q string) {
		t.Helper()
		if _, e := w.db.Exec(ctx, q); e != nil {
			t.Fatal(e)
		}
	}
	exec(`UPDATE integration_tokens SET scopes='{orders.read,support.read}'`)
	w.webhook(w.endpoint.URL+"/other", secret, "order.created")
	exec(`INSERT INTO commerce.support_conversations(visitor_hash,last_at,needs_reply) VALUES(sha256('guest'),now()-interval '20 minutes',true)`)
	if err := inbox.CheckDuty(ctx, s.QueueSupportAlert); err != nil {
		t.Fatal(err)
	}
	w.deliver(s)
	if len(w.received()) != 0 {
		t.Fatal("sent without opt-in")
	}
	w.webhook(w.endpoint.URL+"/alerts", secret, topic)
	exec(`INSERT INTO commerce.support_conversations(visitor_hash,last_at,needs_reply) VALUES(sha256('guest2'),now()-interval '20 minutes',true)`)
	fail := errors.New("delivery queue unavailable")
	if err := inbox.CheckDuty(ctx, func(context.Context, pgx.Tx, string) error { return fail }); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	for range 2 {
		if err := inbox.CheckDuty(ctx, s.QueueSupportAlert); err != nil {
			t.Fatal(err)
		}
	}
	w.deliver(s)
	hits := w.received()
	if len(hits) != 1 {
		t.Fatalf("expected one alert, got %d", len(hits))
	}
	hit := hits[0]
	var got struct {
		ID uuid.UUID `json:"id"`
	}
	if err := json.Unmarshal(hit.body, &got); err != nil || got.ID == uuid.Nil {
		t.Fatal(err)
	}
	expected := fmt.Sprintf(`{"id":"%s","version":1,"type":"support.alert","store_id":"%s","time":"%s","resource":{"id":0,"reason":"overdue"}}`, got.ID, w.store, w.clock.Format(time.RFC3339))
	if string(hit.body) != expected || !verified(secret, w.clock, hit.body, hit.header.Get(HeaderSignature)) || hit.header.Get(HeaderTopic) != topic {
		t.Fatal("unexpected support alert envelope or signature")
	}

	// Recheck current subscription at delivery. No in-flight body should be
	// delivered after a merchant removes the alert topic.
	exec(`INSERT INTO commerce.support_conversations(visitor_hash,last_at,needs_reply) VALUES(sha256('guest3'),now()-interval '20 minutes',true)`)
	if err := inbox.CheckDuty(ctx, s.QueueSupportAlert); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE application_installations SET topics=ARRAY['order.created'] WHERE 'support.alert'=ANY(topics)`)
	w.deliver(s)
	if len(w.received()) != 1 {
		t.Fatal("sent after opting out")
	}
}
