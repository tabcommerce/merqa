package events

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/platformevents"
)

const visitorStoreLimit = 120

// Observe accepts only identity fields after the storefront has checked host, market and permission.
// A separate admission budget prevents browser traffic from exhausting the Bridge intake allowance.
func (s *Service) Observe(ctx context.Context, store uuid.UUID, topic string, product, subscription int64) (Receipt, error) {
	if store == uuid.Nil || !platformevents.VisitorTopic(topic) || product <= 0 || subscription <= 0 {
		return Receipt{}, ErrEnvelope
	}
	if !s.spendFrom(s.visitorBudgets, store, visitorStoreLimit, true) {
		return Receipt{}, ErrRateLimited
	}
	window := s.deps.Now().UTC().Truncate(30 * time.Minute)
	id := uuid.NewSHA1(store, []byte(fmt.Sprintf("subscription/%s/%d/%d/%d", topic, subscription, product, window.Unix())))
	e := envelope{ID: id, Store: store, Version: 1, Type: topic, Time: window, Origin: "platform"}
	e.Resource.Kind, e.Resource.ID, e.Resource.ParentID = "subscribed_product", strconv.FormatInt(product, 10), strconv.FormatInt(subscription, 10)
	raw, err := json.Marshal(e)
	if err != nil {
		return Receipt{}, err
	}
	return s.persist(ctx, e, raw)
}
