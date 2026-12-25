// Package lastgood keeps the central Storefront answering through a short
// PostgreSQL outage. Every origin request reads a few pointers from the
// database (whose host this is, the store's cache generation, its live theme,
// its markets). Themes and page data are already
// in memory, so during a failover those pointers are all a request lacks.
//
// A Memory wraps one such read. It asks the database every time, as before,
// and remembers the answer. Only when the database cannot be reached does it
// answer with what it remembered, and only for MaxAge. A definite answer (no
// such host, store paused, no live theme) is never replaced by a remembered
// one, and it forgets the earlier one.
//
// A response built from a remembered value must not be cached: Mark records
// that on the request, and Middleware turns the response into no-store.
package lastgood

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// MaxAge is how old a remembered value may be when it answers.
	MaxAge = 60 * time.Second
	// probeWait bounds a read that a remembered value could answer: a
	// database that drops packets is found unreachable this fast.
	probeWait = time.Second
	// holdOff is how long, after one read found the database unreachable,
	// remembered values answer without asking again, so a request does not
	// wait probeWait once per read.
	holdOff = 2 * time.Second
)

// Outage is shared by the memories that read one database.
type Outage struct {
	// Now and Logger are optional.
	Now    func() time.Time
	Logger *slog.Logger
	until  atomic.Int64 // unix nanoseconds; remembered values answer until then
}

func (o *Outage) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *Outage) open() bool { return o.now().UnixNano() < o.until.Load() }

func (o *Outage) trip(name string, err error) {
	next := o.now().Add(holdOff).UnixNano()
	// One line per hold-off, not per request.
	if previous := o.until.Swap(next); previous < o.now().UnixNano() && o.Logger != nil {
		o.Logger.Warn("PostgreSQL unreachable; answering from the last known values for up to 60s", "read", name, "error", err)
	}
}

type entry[V any] struct {
	value V
	at    time.Time
}

// Memory remembers the last answer of one kind of read, per key.
type Memory[K comparable, V any] struct {
	outage  *Outage
	name    string
	entries *lru.Cache[K, entry[V]]
}

// New returns a memory of at most size keys. name is what the log calls the read.
func New[K comparable, V any](outage *Outage, name string, size int) *Memory[K, V] {
	entries, err := lru.New[K, entry[V]](size)
	if err != nil {
		panic("lastgood: " + err.Error())
	}
	return &Memory[K, V]{outage: outage, name: name, entries: entries}
}

// Read runs read and remembers its answer. When read fails because the
// database cannot be reached, a value remembered within MaxAge answers
// instead, and ctx's request is marked.
func (m *Memory[K, V]) Read(ctx context.Context, key K, read func(context.Context) (V, error)) (V, error) {
	kept, ok := m.entries.Get(key)
	usable := ok && m.outage.now().Sub(kept.at) <= MaxAge
	if usable && m.outage.open() {
		Mark(ctx)
		return kept.value, nil
	}
	bounded := ctx
	if usable {
		var cancel context.CancelFunc
		bounded, cancel = context.WithTimeout(ctx, probeWait)
		defer cancel()
	}
	value, err := read(bounded)
	if err == nil {
		m.entries.Add(key, entry[V]{value: value, at: m.outage.now()})
		m.outage.until.Store(0)
		return value, nil
	}
	var zero V
	if ctx.Err() != nil {
		// The caller gave up: that says nothing about the database or the key.
		return zero, err
	}
	if !Unreachable(err) {
		m.entries.Remove(key)
		return zero, err
	}
	m.outage.trip(m.name, err)
	if !usable {
		return zero, err
	}
	Mark(ctx)
	return kept.value, nil
}

// Unreachable reports whether err means the database could not be reached or
// was going away, as opposed to having answered.
func Unreachable(err error) bool {
	var connect *pgconn.ConnectError
	var network net.Error
	var server *pgconn.PgError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, net.ErrClosed):
		return true
	case errors.As(err, &connect), errors.As(err, &network):
		return true
	case errors.As(err, &server):
		// Connection exceptions, the server shutting down or starting up, and too many connections.
		return len(server.Code) == 5 && (server.Code[:2] == "08" || server.Code == "57P01" || server.Code == "57P02" || server.Code == "57P03" || server.Code == "53300")
	}
	return false
}

type markKey struct{}

// Middleware gives each request the mark that Read and Mark set, and makes the
// response of a marked request uncacheable: it may have been built from
// values up to MaxAge old, or without something it should have had.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mark := new(atomic.Bool)
		next.ServeHTTP(&noStore{ResponseWriter: w, mark: mark}, r.WithContext(context.WithValue(r.Context(), markKey{}, mark)))
	})
}

// Track gives ctx a mark of its own, for work that outlives one request.
func Track(ctx context.Context) context.Context {
	return context.WithValue(ctx, markKey{}, new(atomic.Bool))
}

// Mark records that ctx's response is not built from current authority.
func Mark(ctx context.Context) {
	if mark, _ := ctx.Value(markKey{}).(*atomic.Bool); mark != nil {
		mark.Store(true)
	}
}

// Marked reports whether Mark was called for ctx's request.
func Marked(ctx context.Context) bool {
	mark, _ := ctx.Value(markKey{}).(*atomic.Bool)
	return mark != nil && mark.Load()
}

type noStore struct {
	http.ResponseWriter
	mark  *atomic.Bool
	wrote bool
}

func (w *noStore) WriteHeader(status int) {
	if !w.wrote && w.mark.Load() {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Del("Cache-Tag")
	}
	w.wrote = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *noStore) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *noStore) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *noStore) Flush() { _ = w.FlushError() }

// ResponseController follows Unwrap through the server's policy wrappers
// and returns write failures to streaming handlers.
func (w *noStore) FlushError() error {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}
