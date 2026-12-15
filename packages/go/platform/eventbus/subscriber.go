package eventbus

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/wake"
)

// Each subscription owns one cursor. Acknowledgment advances it conditionally;
// replay after a crash relies on the existing idempotent consumer operations.
type Subscription struct {
	db           *pgxpool.Pool
	group, topic string
	logger       *slog.Logger
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	idleRead     chan struct{}
}

var notices = struct {
	sync.Mutex
	listeners map[*Subscription]chan struct{}
}{listeners: make(map[*Subscription]chan struct{})}

func signalTopic(topic string) {
	notices.Lock()
	defer notices.Unlock()
	for sub, c := range notices.listeners {
		if sub.topic == topic {
			select {
			case c <- struct{}{}:
			default:
			}
		}
	}
}

func Subscriber(db *pgxpool.Pool, topic, group string, logger *slog.Logger) (*Subscription, error) {
	if topic == "" || group == "" {
		return nil, errors.New("event topic and consumer group are required")
	}
	return &Subscription{db: db, topic: topic, group: group, logger: logger}, nil
}

func (s *Subscription) Subscribe(parent context.Context, topic string) (<-chan *message.Message, error) {
	if s.cancel != nil || topic != s.topic {
		return nil, errors.New("invalid event subscription")
	}
	offsets := pgx.Identifier{"watermill_offsets_" + topic}.Sanitize()
	if _, err := s.db.Exec(parent, "INSERT INTO "+offsets+"(consumer_group,offset_acked,last_processed_transaction_id) VALUES($1,0,'0') ON CONFLICT DO NOTHING", s.group); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	out := make(chan *message.Message)
	hints := make(chan struct{}, 1)
	notices.Lock()
	// Groups on the same store wake together after a quiet period. Queue only
	// their first cursor reads so they can reuse a single pooled connection.
	for sub := range notices.listeners {
		if sub.db == s.db {
			s.idleRead = sub.idleRead
			break
		}
	}
	if s.idleRead == nil {
		s.idleRead = make(chan struct{}, 1)
	}
	notices.listeners[s] = hints
	notices.Unlock()
	s.wg.Go(func() {
		defer close(out)
		defer func() { notices.Lock(); delete(notices.listeners, s); notices.Unlock() }()
		idle := true
		for ctx.Err() == nil {
			delay, err := s.deliver(ctx, offsets, out, idle)
			idle = delay == wake.SafetyInterval
			if err != nil && ctx.Err() == nil {
				s.logger.ErrorContext(ctx, "event dispatch failed", "group", s.group, "error", err)
				delay = time.Second
			}
			if delay <= 0 {
				continue
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
			case <-timer.C:
			case <-hints:
				// PublishTx runs inside a caller-owned transaction. Allow short commits
				// to become visible; the post-commit signal also wakes blocked reads.
				timer.Stop()
				select {
				case <-ctx.Done():
				case <-time.After(20 * time.Millisecond):
				}
			}
			timer.Stop()
		}
	})
	return out, nil
}
func (s *Subscription) Close() error {
	if s.cancel != nil {
		s.cancel()
		s.wg.Wait()
	}
	return nil
}
func (s *Subscription) deliver(ctx context.Context, offsets string, out chan<- *message.Message, idle bool) (time.Duration, error) {
	messages := pgx.Identifier{"watermill_" + s.topic}.Sanitize()
	var id, xid string
	var offset int64
	var body []byte
	var visible bool
	if idle {
		select {
		case s.idleRead <- struct{}{}:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	err := s.db.QueryRow(ctx, `SELECT m.uuid,m.transaction_id::text,m."offset",m.payload,m.transaction_id<pg_snapshot_xmin(pg_current_snapshot()) FROM `+offsets+` o JOIN `+messages+` m ON (m.transaction_id,m."offset")>(o.last_processed_transaction_id,coalesce(o.offset_acked,0)) WHERE o.consumer_group=$1 ORDER BY m.transaction_id,m."offset" LIMIT 1`, s.group).Scan(&id, &xid, &offset, &body, &visible)
	if idle {
		<-s.idleRead
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return wake.SafetyInterval, nil
	}
	if err != nil {
		return 0, err
	}
	if !visible {
		return 200 * time.Millisecond, nil
	}
	msg := message.NewMessage(id, body)
	msg.SetContext(ctx)
	select {
	case out <- msg:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-msg.Nacked():
		return time.Second, nil
	case <-msg.Acked():
		_, err = s.db.Exec(ctx, "UPDATE "+offsets+` SET last_processed_transaction_id=$2::text::xid8,offset_acked=$3 WHERE consumer_group=$1 AND (last_processed_transaction_id,coalesce(offset_acked,0))<($2::text::xid8,$3)`, s.group, xid, offset)
		return 0, err
	}
}

// NotifyCommitted rechecks the native event log, including records emitted by
// PostgreSQL triggers during durable worker turns.
func NotifyCommitted() { signalTopic(Topic) }
