package bootstrap

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	// idleSweeps is how many safety sweeps one observation covers after startup.
	idleSweeps = 3
	// A sweep is due every 15 minutes in production. What it reads does not depend on the wait, so the
	// test shortens the wait. All of a sweep's tasks start within a tenth of it: the rest is silence.
	sweepInterval = 2 * time.Second
	silence       = sweepInterval / 3
)

// idleRun is everything the store's process asked PostgreSQL from startup through idleSweeps sweeps, in
// groups with silence around them: each group is one time the store woke.
type idleRun []map[string]int

func (r idleRun) total() (n int) {
	for _, wake := range r {
		for _, times := range wake {
			n += times
		}
	}
	return n
}

// observeIdle waits for the store's queued work, restarts it and lets it idle. Maintenance runs at startup,
// so the first wake holds one data_retention pass, the only place where the contract lets an installed
// app cost a query (external-apps.md §7.3).
func observeIdle(t *testing.T, e *engine) (run idleRun) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var queued int
		e.scalar(&queued, `SELECT (SELECT count(*) FROM app_event_deliveries WHERE finished_at IS NULL)+(SELECT count(*) FROM river_job WHERE finalized_at IS NULL)+
 (SELECT count(*) FROM watermill_offsets_platform_events o JOIN watermill_platform_events m ON (m.transaction_id,m."offset")>(o.last_processed_transaction_id,coalesce(o.offset_acked,0)))`)
		if queued == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d rows still queued", queued)
		}
	}
	e.stop()
	e.sql.take()
	e.start(sweepInterval)
	defer e.stop()
	var seen []statement
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		seen = append(seen, e.sql.take()...)
		sweeps := 0
		for _, s := range seen {
			if strings.Contains(s.text, "-- name: RuntimeDeadlines") {
				sweeps++
			}
		}
		if sweeps <= idleSweeps || time.Since(seen[len(seen)-1].at) < silence {
			continue
		}
		for i, s := range seen {
			if i == 0 || s.at.Sub(seen[i-1].at) >= silence {
				run = append(run, map[string]int{})
			}
			run[len(run)-1][strings.Join(strings.Fields(s.text), " ")]++
		}
		return run
	}
	t.Fatalf("no silence after %d sweeps: %d statements", idleSweeps, len(seen))
	return nil
}

// The hard gate on resident cost: a store with an installed app that has an active subscription wakes as
// often and runs exactly the statements it ran without the app, and sends the app nothing.
func TestInstalledAppAddsNoIdleQueries(t *testing.T) {
	e, app := startEngine(t), startSample(t)
	e.product("Mug")
	// Let a new store finish its one-time work, such as publishing the key the storefront waits for.
	e.sql.settle(t, 2*time.Second)
	without := observeIdle(t, e)

	e.start(0)
	app.install(e, "products.read")
	app.waitEvent(e, "product.changed", e.product("Cup"))
	var active int
	if e.scalar(&active, "SELECT count(*) FROM application_installations WHERE desired_state='active'"); active != 1 {
		t.Fatalf("%d active subscriptions", active)
	}
	hits := app.hits.Load()
	with := observeIdle(t, e)
	t.Logf("statements: %d without the app, %d with it", without.total(), with.total())
	if len(with) != len(without) || len(with) != idleSweeps+1 {
		t.Fatalf("%d wakes with the app, %d without, want startup and %d sweeps", len(with), len(without), idleSweeps)
	}
	for wake := range with {
		for _, sample := range []idleRun{without, with} {
			scans := 0
			for sql, count := range sample[wake] {
				if strings.Contains(sql, "-- name: NextMediaCleanupDeadline") {
					scans += count
				}
				if strings.Contains(sql, "-- name: NextMediaCleanup :many") {
					t.Errorf("wake %d: an idle library tried to claim work", wake)
				}
			}
			if scans == 0 || (wake > 0 && scans != 1) {
				t.Errorf("wake %d: got %d library deadline scans", wake, scans)
			}
		}
		for _, s := range slices.Sorted(maps.Keys(with[wake])) {
			now, before := with[wake][s], without[wake][s]
			// The event consumers poll once per commit hint, and hints merge by chance while the store starts.
			if wake == 0 && before > 0 && strings.Contains(s, `FROM "watermill_offsets_platform_events"`) {
				continue
			}
			if now > before {
				t.Errorf("wake %d: %d times with the app, %d without: %.300s", wake, now, before, s)
			}
		}
	}
	if n := app.hits.Load() - hits; n != 0 {
		t.Errorf("an idle store sent the app %d requests", n)
	}
}

func TestIdleLogIgnoresOnlyPoolPing(t *testing.T) {
	var log sqlLog
	log.add("-- ping")
	log.add("-- ping\nSELECT 1")
	log.add("SELECT 1")
	if got := log.take(); len(got) != 2 || got[0].text != "-- ping\nSELECT 1" || got[1].text != "SELECT 1" {
		t.Fatalf("unexpected idle statements: %v", got)
	}
}
