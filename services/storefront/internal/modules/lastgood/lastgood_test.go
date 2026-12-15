package lastgood

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var errDown = &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}

type clock struct{ at time.Time }

func (c *clock) now() time.Time       { return c.at }
func (c *clock) pass(d time.Duration) { c.at = c.at.Add(d) }
func newClock() *clock                { return &clock{at: time.Unix(1_800_000_000, 0)} }
func answer(v string, err error) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return v, err }
}

func TestRememberedValueAnswersWhileTheDatabaseIsUnreachable(t *testing.T) {
	c := newClock()
	m := New[string, string](&Outage{Now: c.now}, "host", 8)
	ctx := Track(context.Background())
	if got, err := m.Read(ctx, "shop.test", answer("store-1", nil)); got != "store-1" || err != nil || Marked(ctx) {
		t.Fatalf("first read: %q %v marked=%v", got, err, Marked(ctx))
	}
	c.pass(59 * time.Second)
	if got, err := m.Read(ctx, "shop.test", answer("", errDown)); got != "store-1" || err != nil || !Marked(ctx) {
		t.Fatalf("during the outage: %q %v marked=%v", got, err, Marked(ctx))
	}
	// A key never read has nothing to answer with.
	if _, err := m.Read(context.Background(), "other.test", answer("", errDown)); !errors.Is(err, errDown) {
		t.Fatalf("unknown key: %v", err)
	}
	// Past MaxAge the outage is the answer.
	c.pass(2 * time.Second)
	if got, err := m.Read(context.Background(), "shop.test", answer("", errDown)); !errors.Is(err, errDown) {
		t.Fatalf("after 61s: %q %v", got, err)
	}
}

func TestADefiniteAnswerIsNeverReplaced(t *testing.T) {
	gone := errors.New("no store on this host")
	c := newClock()
	m := New[string, string](&Outage{Now: c.now}, "host", 8)
	ctx := context.Background()
	m.Read(ctx, "shop.test", answer("store-1", nil))
	// The store is paused: the database says so.
	if _, err := m.Read(ctx, "shop.test", answer("", gone)); !errors.Is(err, gone) {
		t.Fatalf("definite answer: %v", err)
	}
	// An outage right after does not bring the store back.
	if got, err := m.Read(ctx, "shop.test", answer("", errDown)); !errors.Is(err, errDown) {
		t.Fatalf("paused store served from memory: %q %v", got, err)
	}
	// A newer value replaces the remembered one.
	m.Read(ctx, "shop.test", answer("store-1", nil))
	c.pass(3 * time.Second)
	m.Read(ctx, "shop.test", answer("store-2", nil))
	c.pass(3 * time.Second)
	if got, _ := m.Read(ctx, "shop.test", answer("", errDown)); got != "store-2" {
		t.Fatalf("remembered %q, want the latest", got)
	}
}

func TestOneUnreachableReadSparesTheOthersTheWait(t *testing.T) {
	c := newClock()
	outage := &Outage{Now: c.now}
	hosts, themes := New[string, string](outage, "host", 8), New[string, int](outage, "theme", 8)
	ctx := context.Background()
	hosts.Read(ctx, "shop.test", answer("store-1", nil))
	themes.Read(ctx, "store-1", func(context.Context) (int, error) { return 7, nil })
	hosts.Read(ctx, "shop.test", answer("", errDown))
	asked := 0
	read := func(context.Context) (int, error) { asked++; return 0, errDown }
	for i := 0; i < 5; i++ {
		if got, err := themes.Read(ctx, "store-1", read); got != 7 || err != nil {
			t.Fatalf("held off: %d %v", got, err)
		}
	}
	if asked != 0 {
		t.Fatalf("asked the unreachable database %d times within the hold-off", asked)
	}
	// After the hold-off the database is asked again, and its answer ends the outage for every read.
	c.pass(holdOff + time.Millisecond)
	if got, _ := themes.Read(ctx, "store-1", func(context.Context) (int, error) { asked++; return 8, nil }); got != 8 || asked != 1 {
		t.Fatalf("after the hold-off: %d, asked %d", got, asked)
	}
	hosts.Read(ctx, "shop.test", answer("", errDown))
	themes.Read(ctx, "other", func(context.Context) (int, error) { return 1, nil })
	called := false
	hosts.Read(ctx, "shop.test", func(context.Context) (string, error) { called = true; return "store-1", nil })
	if !called {
		t.Fatal("a successful read did not end the hold-off")
	}
}

func TestAReadThatHangsIsBoundedOnlyWhenAValueIsRemembered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New[string, string](&Outage{}, "host", 8)
		ctx := context.Background()
		m.Read(ctx, "shop.test", answer("store-1", nil))
		hang := func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() }
		start := time.Now()
		if got, err := m.Read(ctx, "shop.test", hang); got != "store-1" || err != nil {
			t.Fatalf("hanging read: %q %v", got, err)
		}
		if took := time.Since(start); took != probeWait {
			t.Fatalf("waited %s, want %s", took, probeWait)
		}
		// A longer caller deadline distinguishes it from the shorter probe budget.
		const callerWait = 2 * probeWait
		start = time.Now()
		caller, cancel := context.WithTimeout(ctx, callerWait)
		defer cancel()
		if _, err := m.Read(caller, "other.test", hang); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unknown key: %v", err)
		}
		if took := time.Since(start); took != callerWait {
			t.Fatalf("unknown key waited %s, want caller's deadline %s", took, callerWait)
		}
	})
}

func TestTheCallersOwnCancellationIsNotAnOutage(t *testing.T) {
	outage := &Outage{}
	m := New[string, string](outage, "host", 8)
	m.Read(context.Background(), "shop.test", answer("store-1", nil))
	ctx, cancel := context.WithCancel(Track(context.Background()))
	cancel()
	if _, err := m.Read(ctx, "shop.test", func(ctx context.Context) (string, error) { return "", ctx.Err() }); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller: %v", err)
	}
	if outage.open() || Marked(ctx) {
		t.Fatal("a cancelled request was taken for an outage")
	}
	// The remembered value is still there for a real outage.
	if got, _ := m.Read(context.Background(), "shop.test", answer("", errDown)); got != "store-1" {
		t.Fatalf("remembered %q", got)
	}
}

func TestUnreachable(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"connection refused":    {errDown, true},
		"connect error":         {&pgconn.ConnectError{}, true},
		"wrapped connect error": {fmt.Errorf("acquire: %w", &pgconn.ConnectError{}), true},
		"connection reset":      {&net.OpError{Op: "read", Err: syscall.ECONNRESET}, true},
		"closed mid-query":      {io.ErrUnexpectedEOF, true},
		"eof":                   {io.EOF, true},
		"probe deadline":        {context.DeadlineExceeded, true},
		"server shutting down":  {&pgconn.PgError{Code: "57P01"}, true},
		"server starting up":    {&pgconn.PgError{Code: "57P03"}, true},
		"connection failure":    {&pgconn.PgError{Code: "08006"}, true},
		"too many connections":  {&pgconn.PgError{Code: "53300"}, true},
		"no rows":               {pgx.ErrNoRows, false},
		"undefined table":       {&pgconn.PgError{Code: "42P01"}, false},
		"statement timeout":     {&pgconn.PgError{Code: "57014"}, false},
		"permission denied":     {&pgconn.PgError{Code: "42501"}, false},
		"some other error":      {errors.New("open storefront secret: bad key"), false},
		"caller cancelled":      {context.Canceled, false},
	} {
		if got := Unreachable(c.err); got != c.want {
			t.Errorf("%s: unreachable=%v, want %v", name, got, c.want)
		}
	}
}

func TestMarkedResponseIsNotCached(t *testing.T) {
	page := func(mark bool) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if mark {
				Mark(r.Context())
			}
			w.Header().Set("Cache-Control", "public, max-age=0, s-maxage=3600")
			w.Header().Set("Cache-Tag", "store:1,product:2")
			_, _ = w.Write([]byte("page"))
		})).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		return rec
	}
	if got := page(false).Header(); got.Get("Cache-Control") != "public, max-age=0, s-maxage=3600" || got.Get("Cache-Tag") == "" {
		t.Fatalf("unmarked response changed: %v", got)
	}
	marked := page(true)
	if got := marked.Header(); got.Get("Cache-Control") != "no-store" || got.Get("Cache-Tag") != "" || marked.Body.String() != "page" {
		t.Fatalf("marked response: %v %q", got, marked.Body.String())
	}
	// Without the middleware Mark is a no-op.
	Mark(context.Background())
	if Marked(context.Background()) {
		t.Fatal("marked a context without a request")
	}
}
