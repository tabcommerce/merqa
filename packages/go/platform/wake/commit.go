package wake

import (
	"context"
	"sync/atomic"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/platform/fence"
)

type schedulerKey struct{}
type workerKey struct{}

// WithScheduler passes the store's scheduler through startup to pool and workers.
func WithScheduler(ctx context.Context, s *Scheduler) context.Context {
	return context.WithValue(ctx, schedulerKey{}, s)
}
func FromContext(ctx context.Context) *Scheduler {
	s, _ := ctx.Value(schedulerKey{}).(*Scheduler)
	return s
}
func WorkerContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, workerKey{}, true)
}

// A process serves one store. Request-side caches can observe committed edits
// without keeping a database listener or opening a connection while idle.
var storeRevision atomic.Uint64

func StoreRevision() uint64 { return storeRevision.Load() }

// CommitTracer is private to one pgx connection. PostgreSQL's reply supplies
// the transaction outcome even if COMMIT actually rolled back an aborted tx.
type CommitTracer struct {
	OnSuccess   func()
	work        bool
	notifyWork  func()
	changed     bool
	scheduler   *Scheduler
	dirty       bool
	afterCommit func()
}

func NewCommitTracer(s *Scheduler) *CommitTracer { return &CommitTracer{scheduler: s} }
func (t *CommitTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}
func (t *CommitTracer) TraceQueryEnd(ctx context.Context, c *pgx.Conn, d pgx.TraceQueryEndData) {
	if d.Err == nil && t.OnSuccess != nil {
		t.OnSuccess()
	}
	tag := d.CommandTag
	// A readiness ping can renew both slots without changing any store data.
	if tag.RowsAffected() > 0 && (tag.Insert() || tag.Update() || tag.Delete()) && !fence.IsRenewal(ctx) {
		t.changed = true
		t.dirty = t.dirty || ctx.Value(workerKey{}) == nil
	}
	if c.PgConn().TxStatus() != 'I' {
		return
	}
	if d.Err == nil && tag.String() != "ROLLBACK" {
		if t.changed {
			storeRevision.Add(1)
		}
		if t.afterCommit != nil {
			t.afterCommit()
		}
		if t.work {
			t.notifyWork()
		}
		if t.dirty && t.scheduler != nil {
			t.scheduler.Notify()
		}
	}
	t.work = false
	t.changed = false
	t.dirty = false
	t.afterCommit = nil
}

// OnCommit arranges a coalesced outbox hint on a traced runtime transaction.
// Standalone publishers without the runtime tracer can use an advisory hint.
func OnCommit(tx pgx.Tx, notify func()) bool {
	tracer, ok := tx.Conn().Config().Tracer.(*CommitTracer)
	if !ok {
		return false
	}
	prior := tracer.afterCommit
	if prior == nil {
		tracer.afterCommit = notify
	} else {
		tracer.afterCommit = func() { prior(); notify() }
	}
	return true
}

// Batch and COPY may commit implicitly without a TraceQueryEnd callback.
func (t *CommitTracer) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}
func (t *CommitTracer) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (t *CommitTracer) TraceBatchEnd(ctx context.Context, c *pgx.Conn, d pgx.TraceBatchEndData) {
	t.TraceQueryEnd(ctx, c, pgx.TraceQueryEndData{Err: d.Err})
}
func (t *CommitTracer) TraceCopyFromStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceCopyFromStartData) context.Context {
	return ctx
}
func (t *CommitTracer) TraceCopyFromEnd(ctx context.Context, c *pgx.Conn, d pgx.TraceCopyFromEndData) {
	t.TraceQueryEnd(ctx, c, pgx.TraceQueryEndData{Err: d.Err, CommandTag: d.CommandTag})
}
