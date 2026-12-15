package notifications

import (
	"context"
	"testing"

	"tabcommerce.io/jobs/internal/modules/eventquarantine"
	"tabcommerce.io/platform/pgtest"
)

// CASE-CONSUMERS-MARK-MALFORMED: an event the notifications consumer cannot decode is the event's fault.
func TestNotificationsConsumerMarksMalformedEvents(t *testing.T) {
	s := New(Deps{DB: pgtest.Pool(t)})
	for _, raw := range []string{`not json`, `{"id":"x","changes":{"template":"order_confirmation"}}`} {
		if class := eventquarantine.Class(s.Consume(context.Background(), []byte(raw))); class != eventquarantine.ClassMalformed {
			t.Fatalf("%s: class %q", raw, class)
		}
	}
}
