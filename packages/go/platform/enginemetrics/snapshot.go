// Package enginemetrics collects bounded, process-local observations for one store.
package enginemetrics

import (
	"context"
	"fmt"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tabcommerce.io/platform/schemaversion"
)

type key struct{}

func WithSnapshot(ctx context.Context, s *Snapshot) context.Context {
	return context.WithValue(ctx, key{}, s)
}

func FromContext(ctx context.Context) *Snapshot {
	s, _ := ctx.Value(key{}).(*Snapshot)
	return s
}

// Payment is also the fixed-size pipe record. Only numbers cross the boundary.
type Payment struct {
	Updated, Pending, Oldest, Findings int64
}

type Snapshot struct {
	success atomic.Int64
	mu      sync.Mutex
	values  observations
}

type observations struct {
	engine, postgres         string
	leaseUpdated, held       int64
	mediaUpdated, mediaBytes int64
	queueUpdated             int64
	oldest                   time.Time
	payment                  Payment
}

// Images built without VCS metadata can still carry a release tag or digest.
// Never emit an arbitrary image name, registry path or customer-defined tag.
var release = regexp.MustCompile(`(?:@(sha256:[a-f0-9]{64})|:(v?[0-9]+\.[0-9]+\.[0-9]+|[0-9]{4}-[0-9]{2}-[0-9]{2}))$`)

func imageVersion(image string) string {
	if m := release.FindStringSubmatch(image); m != nil {
		return m[1] + m[2]
	}
	return "dev"
}

func (s *Snapshot) Start(postgres, image string) {
	engine := imageVersion(image)
	if info, ok := debug.ReadBuildInfo(); ok {
		if info.Main.Version != "" && info.Main.Version != "(devel)" {
			engine = info.Main.Version
		} else {
			for _, setting := range info.Settings {
				if setting.Key == "vcs.revision" {
					engine = setting.Value
				}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values.engine = engine
	s.values.postgres, _, _ = strings.Cut(postgres, " ")
}

func (s *Snapshot) Lease(held bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values.leaseUpdated = time.Now().Unix()
	s.values.held = 0
	if held {
		s.values.held = 1
	}
}

func (s *Snapshot) Success() {
	s.success.Store(time.Now().Unix())
}

func (s *Snapshot) Media(bytes int64, updated time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values.mediaUpdated = updated.Unix()
	s.values.mediaBytes = bytes
}

func (s *Snapshot) Queue(oldest, updated time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values.queueUpdated = updated.Unix()
	s.values.oldest = oldest
}

func (s *Snapshot) Payment(p Payment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values.payment = p
}

// Text copies the observations before formatting. No lock spans a client write.
func (s *Snapshot) Text(now time.Time) string {
	s.mu.Lock()
	v := s.values
	s.mu.Unlock()
	var b strings.Builder
	gauge := func(name string, n int64) { fmt.Fprintf(&b, "merqa_%s %d\n", name, n) }
	age := func(since int64) int64 { return max(0, now.Unix()-since) }
	// Lease acquisition starts only after the actual migration head is verified.
	if v.engine != "" && v.leaseUpdated != 0 {
		fmt.Fprintf(&b, "merqa_build_info{engine=%q,postgres=%q,schema=\"%d\"} 1\n", v.engine, v.postgres, schemaversion.Head)
	}
	if v.leaseUpdated != 0 {
		gauge("lease_held", v.held)
		gauge("lease_updated_timestamp_seconds", v.leaseUpdated)
	}
	if at := s.success.Load(); at != 0 {
		gauge("db_last_success_timestamp_seconds", at)
		gauge("db_last_success_age_seconds", age(at))
	}
	if v.mediaUpdated != 0 {
		gauge("media_updated_timestamp_seconds", v.mediaUpdated)
		gauge("media_bytes", v.mediaBytes)
	}
	if v.queueUpdated != 0 {
		gauge("queue_updated_timestamp_seconds", v.queueUpdated)
		if !v.oldest.IsZero() {
			gauge("queue_oldest_age_seconds", age(v.oldest.Unix()))
		}
	}
	if p := v.payment; p.Updated != 0 {
		gauge("payment_updated_timestamp_seconds", p.Updated)
		gauge("payment_pending", p.Pending)
		if p.Pending > 0 {
			gauge("payment_pending_oldest_age_seconds", age(p.Oldest))
		}
		gauge("payment_reconciliation_findings", p.Findings)
	}
	return b.String()
}
