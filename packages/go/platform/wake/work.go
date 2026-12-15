package wake

import (
	"context"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TraceWork installs a per-connection marker. A notice identifies writes
// hidden by CTEs, triggers and driver SQL. Only a successful commit emits the hint.
func TraceWork(c *pgx.ConnConfig, tracer *CommitTracer, notify func()) {
	c.Tracer = tracer
	c.RuntimeParams["merqa.local_work_hint"] = "on"
	previous := c.OnNotice
	c.OnNotice = func(conn *pgconn.PgConn, n *pgconn.Notice) {
		if n.Code == "MQ001" {
			tracer.work = true
			return
		}
		if previous != nil {
			previous(conn, n)
		}
	}
	tracer.notifyWork = notify
}

// ReadWorkPipe coalesces bytes from the supervised payment child. The pipe
// carries only commit hints; the receiver reads all job data from PostgreSQL.
func ReadWorkPipe(r io.Reader, notify func()) {
	var buf [256]byte
	for {
		n, err := r.Read(buf[:])
		if n > 0 {
			notify()
		}
		if err != nil {
			return
		}
	}
}

// ListenWork is used when the worker and web run independently. Keep the
// checked-out connection within the worker pool budget. After every LISTEN,
// rescan durable state to cover commits made while disconnected.
func ListenWork(ctx context.Context, db *pgxpool.Pool, notify func(), ready func()) error {
	for ctx.Err() == nil {
		err := func() error {
			pooled, err := db.Acquire(ctx)
			if err != nil {
				return err
			}
			listener := pooled.Conn()
			if db.Config().MaxConns == 1 {
				// An explicitly single-slot pool must still be able to run the
				// job. The listener fits in the worker's remaining role budget.
				listener = pooled.Hijack()
			} else {
				defer pooled.Release()
			}
			defer listener.Close(context.Background())
			if _, err := listener.Exec(ctx, "LISTEN merqa_store_work"); err != nil {
				return err
			}
			notify()
			if ready != nil {
				ready()
				ready = nil
			}
			for {
				if _, err := listener.WaitForNotification(ctx); err != nil {
					return err
				}
				notify()
			}
		}()
		if ready != nil && err != nil {
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}
