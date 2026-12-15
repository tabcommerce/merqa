// Package events receives authenticated merchant events on the store's platform host.
package events

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/platformevents"

	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

var (
	ErrEnvelope    = errors.New("invalid event envelope")
	ErrConflict    = errors.New("event identity was reused with different content")
	ErrRateLimited = errors.New("too many events from this store")
)

type Deps struct {
	VisitorHook platformevents.CustomerHook
	DB          *pgxpool.Pool
	Logger      *slog.Logger
	Now         func() time.Time
}
type Service struct {
	deps           Deps
	mu             sync.Mutex
	visitorBudgets map[uuid.UUID]*budget
}

type budget struct {
	window time.Time
	used   int
}

func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{deps: d, visitorBudgets: map[uuid.UUID]*budget{}}
}
func (s *Service) spendFrom(budgets map[uuid.UUID]*budget, store uuid.UUID, limit int, bounded bool) bool {
	now := s.deps.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	b := budgets[store]
	if b == nil || now.Sub(b.window) >= time.Minute {
		if len(budgets) >= 10000 {
			for id, old := range budgets {
				if now.Sub(old.window) >= time.Minute {
					delete(budgets, id)
				}
			}
		}
		if bounded && len(budgets) >= 10000 {
			return false
		}
		b = &budget{window: now}
		budgets[store] = b
	}
	if b.used >= limit {
		return false
	}
	b.used++
	return true
}

// Receipt acknowledges an event; Stored says whether a consumer wanted it kept (platform-events.md "Delivery").
type Receipt struct {
	ID       string `json:"id"`
	Accepted bool   `json:"accepted"`
	Stored   bool   `json:"stored"`
}
type envelope struct {
	Evaluated bool      `json:"klaviyo_evaluated,omitempty"`
	ID        uuid.UUID `json:"id"`
	Store     uuid.UUID `json:"store_id"`
	Version   int       `json:"version"`
	Type      string    `json:"type"`
	Time      time.Time `json:"time"`

	Resource struct {
		Kind     string `json:"kind"`
		ID       string `json:"id"`
		ParentID string `json:"parent_id,omitempty"`

		RefundID string `json:"refund_id,omitempty"`
	} `json:"resource"`
	Changes map[string]string `json:"changes,omitempty"`
	Origin  string            `json:"origin"`
}

func (s *Service) persist(ctx context.Context, e envelope, raw []byte) (Receipt, error) {
	var empty Receipt
	q := sqlc.New(s.deps.DB)
	// The platform decides what to keep: an event no consumer wants is acknowledged and dropped,
	// writing nothing (a retry is evaluated and dropped again).
	wanted, err := platformevents.Wanted(ctx, platformevents.Event{StoreID: e.Store, Type: e.Type, Origin: e.Origin, Kind: e.Resource.Kind, ResourceID: e.Resource.ID, Changes: e.Changes})
	if err != nil {
		return empty, err
	}
	if !wanted {
		return Receipt{ID: e.ID.String(), Accepted: true}, nil
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback(ctx)
	tq := q.WithTx(tx)
	hash := sha256.Sum256(raw)
	added, err := tq.InsertEventReceipt(ctx, sqlc.InsertEventReceiptParams{EventID: e.ID, BodyHash: hash[:]})
	if err != nil {
		return empty, err
	}
	if added == 0 {
		previous, err := tq.EventReceiptHash(ctx, e.ID)
		if err != nil {
			return empty, err
		}
		if !hmac.Equal(previous, hash[:]) {
			return empty, ErrConflict
		}
	} else {
		if s.deps.VisitorHook != nil && platformevents.VisitorTopic(e.Type) {
			e.Evaluated = true
			raw, err = json.Marshal(e)
			if err != nil {
				return empty, err
			}
			if err = s.deps.VisitorHook(ctx, tx, e.Store, raw); err != nil {
				return empty, err
			}
		}
		if err = eventbus.PublishTx(ctx, tx, eventbus.Topic, e.ID.String(), raw, s.deps.Logger); err != nil {
			return empty, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return empty, err
	}
	return Receipt{ID: e.ID.String(), Accepted: true, Stored: true}, nil
}
