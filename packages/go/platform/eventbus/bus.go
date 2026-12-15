// Package eventbus wires Watermill SQL to the platform's existing pgx pool.
package eventbus

import (
	"context"
	"log/slog"
	"time"

	"github.com/ThreeDotsLabs/watermill"
	watersql "github.com/ThreeDotsLabs/watermill-sql/v4/pkg/sql"
	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/wake"
)

const Topic = "platform_events"

// Initialize is called by db-migrator, not on a request or worker hot path.
func Initialize(ctx context.Context, pool *pgxpool.Pool, topic string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s, err := watersql.NewSubscriber(watersql.BeginnerFromPgx(pool), watersql.SubscriberConfig{
		ConsumerGroup: "schema", SchemaAdapter: watersql.DefaultPostgreSQLSchema{}, OffsetsAdapter: watersql.DefaultPostgreSQLOffsetsAdapter{}, InitializeSchema: true,
	}, watermill.NopLogger{})
	if err != nil {
		return err
	}
	defer s.Close()
	return s.SubscribeInitialize(topic)
}

// PublishTx neither commits nor rolls back the caller's transaction. Intake
// receipts and messages must be written in that same transaction.
func PublishTx(ctx context.Context, tx pgx.Tx, topic, id string, body []byte, logger *slog.Logger) error {
	return PublishMessagesTx(ctx, tx, topic, logger, Entry{ID: id, Body: body})
}

// Entry is one event as it is stored in the bus log.
type Entry struct {
	ID   string
	Body []byte
}

// PublishMessagesTx writes a batch with one Watermill INSERT in the caller’s transaction.
func PublishMessagesTx(ctx context.Context, tx pgx.Tx, topic string, logger *slog.Logger, entries ...Entry) error {
	p, err := watersql.NewPublisher(watersql.TxFromPgx(tx), watersql.PublisherConfig{SchemaAdapter: watersql.DefaultPostgreSQLSchema{}}, logAdapter{logger})
	if err != nil {
		return err
	}
	defer p.Close()
	msgs := make([]*message.Message, 0, len(entries))
	for _, entry := range entries {
		msg := message.NewMessage(entry.ID, entry.Body)
		msg.SetContext(ctx)
		msgs = append(msgs, msg)
	}
	if err := p.Publish(topic, msgs...); err != nil {
		return err
	}
	if !wake.OnCommit(tx, func() { signalTopic(topic) }) {
		signalTopic(topic)
	}
	return nil
}

// Do not pass SQL arguments/payload fields from a library into application logs.
type logAdapter struct{ logger *slog.Logger }

func (l logAdapter) Error(msg string, err error, _ watermill.LogFields) {
	l.logger.Error(msg, "error", err)
}
func (l logAdapter) Info(msg string, _ watermill.LogFields)           { l.logger.Info(msg) }
func (l logAdapter) Debug(msg string, _ watermill.LogFields)          { l.logger.Debug(msg) }
func (l logAdapter) Trace(string, watermill.LogFields)                {}
func (l logAdapter) With(watermill.LogFields) watermill.LoggerAdapter { return l }

// Cleanup removes one bounded batch behind every consumer's committed cursor.
// Required groups must be registered first; a new consumer can replay retained messages only.
func Cleanup(ctx context.Context, pool *pgxpool.Pool, topic string, required []string, before time.Time) (int64, error) {
	messages := pgx.Identifier{"watermill_" + topic}.Sanitize()
	offsets := pgx.Identifier{"watermill_offsets_" + topic}.Sanitize()
	// Watermill's created_at is timestamp without time zone, filled by
	// CURRENT_TIMESTAMP in the session's TimeZone (the server default, not
	// necessarily UTC). Passing the cutoff as timestamptz makes PostgreSQL read
	// created_at in that same TimeZone, whatever the caller's or server's zone.
	result, err := pool.Exec(ctx, `DELETE FROM `+messages+` WHERE (transaction_id,"offset") IN (
 SELECT m.transaction_id,m."offset" FROM `+messages+` m
 WHERE m.created_at < $1::timestamptz
 AND EXISTS(SELECT 1 FROM `+offsets+`)
 AND NOT EXISTS(SELECT 1 FROM unnest($2::text[]) g WHERE NOT EXISTS(SELECT 1 FROM `+offsets+` o WHERE o.consumer_group=g))
 AND NOT EXISTS(SELECT 1 FROM `+offsets+` o WHERE (o.last_processed_transaction_id,COALESCE(o.offset_acked,0)) < (m.transaction_id,m."offset"))
 ORDER BY m.transaction_id,m."offset" LIMIT 1000)`, before, required)
	return result.RowsAffected(), err
}

// Querier is a pool or a transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Messages reads messages of a topic's log by ID (the message UUID, the platform event ID): the payload
// exactly as subscribers receive it, the first copy when an ID was published more than once. An ID
// missing from the result has left the log (Cleanup) or was never in it.
// ponytail: the log has no index on uuid (Watermill creates the table, after the migrations), so a call
// scans the retained days once; callers pass all their IDs at once. If the Ops page or a replay batch
// gets slow, create the index in Initialize.
func Messages(ctx context.Context, db Querier, topic string, ids []string) (map[string][]byte, error) {
	out := make(map[string][]byte, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	messages := pgx.Identifier{"watermill_" + topic}.Sanitize()
	rows, err := db.Query(ctx, `SELECT DISTINCT ON (uuid) uuid, payload::text FROM `+messages+` WHERE uuid = ANY($1::text[]) ORDER BY uuid, transaction_id, "offset"`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, payload string
		if err := rows.Scan(&id, &payload); err != nil {
			return nil, err
		}
		out[id] = []byte(payload)
	}
	return out, rows.Err()
}

// LaterAboutSameResource reads, for a message of the topic's log, its store_id and the IDs of the
// messages after it (in log order) about the same resource of the same store: the envelope's store_id,
// resource.kind and resource.id (platform-events.md "Envelope"). A message missing from the log, or
// without those fields, has none. Scans the log like Messages.
func LaterAboutSameResource(ctx context.Context, db Querier, topic, id string) (store string, later []string, err error) {
	messages := pgx.Identifier{"watermill_" + topic}.Sanitize()
	rows, err := db.Query(ctx, `WITH q AS (SELECT transaction_id, "offset", payload FROM `+messages+` WHERE uuid = $1 ORDER BY transaction_id, "offset" LIMIT 1)
SELECT q.payload->>'store_id', m.uuid FROM q JOIN `+messages+` m
 ON (m.transaction_id, m."offset") > (q.transaction_id, q."offset")
 AND m.payload->>'store_id' = q.payload->>'store_id'
 AND m.payload->'resource'->>'kind' = q.payload->'resource'->>'kind'
 AND m.payload->'resource'->>'id' = q.payload->'resource'->>'id'
ORDER BY m.transaction_id, m."offset"`, id)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var next string
		if err := rows.Scan(&store, &next); err != nil {
			return "", nil, err
		}
		later = append(later, next)
	}
	return store, later, rows.Err()
}
