package webhookinterest

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
)

// An edition without billing (OSS): intake keeps a custom application's topic started on the platform
// though the store has no entitlement observation, and drops what no subscriber would receive. Where an
// edition sets the plan check (the seam), a store without api_access is dropped.
func TestOSSIntakeKeepsCustomApplicationEventsWithoutEntitlement(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store, owner := pgtest.Store(t, db), uuid.New()
	for _, sql := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Owner','x')`, []any{owner, owner.String() + "@example.test"}},
		{`INSERT INTO application_installations(id,creator_id,name,topics,desired_state,revision,config,created_at,updated_at) VALUES($1,$2,'ERP','{product.changed,product.viewed,cart.added}','active',1,'\x01',now(),now())`, []any{uuid.New(), owner}},
	} {
		if _, err := db.Exec(ctx, sql.q, sql.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM watermill_platform_events WHERE payload->>'store_id'=$1`, store.String())
	})
	now := time.Now().UTC().Truncate(time.Second)
	saved := platformevents.Consumers
	t.Cleanup(func() { platformevents.Consumers = saved })
	interest := &Interest{DB: db, Now: func() time.Time { return now }}
	for _, topic := range []string{"product.viewed", "cart.added"} {
		got, err := interest.Interested(ctx, platformevents.Event{StoreID: store, Type: topic, Origin: "platform", ResourceID: "12"})
		if err != nil || !got {
			t.Fatalf("custom webhook is the only subscriber for %s: %v, %v", topic, got, err)
		}
	}
	platformevents.Register(platformevents.Apps.With(interest.Interested))
	for _, tc := range []struct {
		topic, origin string
		want          bool
	}{{"product.changed", "platform", true}, {"product.changed", "woo", false}, {"product.deleted", "platform", false}} {
		got, err := platformevents.Wanted(ctx, platformevents.Event{StoreID: store, Type: tc.topic, Origin: tc.origin, Kind: "product", ResourceID: "12"})
		if err != nil || got != tc.want {
			t.Fatalf("%s/%s: %t, %v", tc.topic, tc.origin, got, err)
		}
	}
}
