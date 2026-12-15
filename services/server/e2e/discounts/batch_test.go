package discounts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	jobs "tabcommerce.io/jobs/serverruntime"
)

// BatchDriver is what the batch scenario needs from a running store.
type BatchDriver interface {
	// StartBatch asks the store (as the public API would) to generate count codes for a rule.
	StartBatch(ctx context.Context, count int) (string, error)
	// RunWorker runs the batch job worker until ctx ends; cancelling ctx is the kill.
	RunWorker(ctx context.Context) error
	// Progress reads the batch row: codes committed so far and status.
	Progress(ctx context.Context, batch string) (int, string, error)
	// Codes lists every code the batch created.
	Codes(ctx context.Context, batch string) ([]string, error)
}

const (
	batchSize      = 100_000
	batchKillAfter = batchSize * 37 / 100
	batchDone      = "completed"
)

// runBatchScenario: start a 100,000-code batch, kill the worker once a third has committed,
// restart it, and require completion with every code present exactly once and progress that never
// went backwards.
func runBatchScenario(ctx context.Context, d BatchDriver) error {
	id, err := d.StartBatch(ctx, batchSize)
	if err != nil {
		return fmt.Errorf("start batch: %w", err)
	}
	last := 0
	observe := func() (int, string, error) {
		n, status, err := d.Progress(ctx, id)
		if err != nil {
			return 0, "", fmt.Errorf("progress: %w", err)
		}
		if n < last {
			return 0, "", fmt.Errorf("progress went back from %d to %d", last, n)
		}
		last = n
		return n, status, nil
	}
	run := func(kill bool) error {
		wctx, cancel := context.WithCancel(ctx)
		defer cancel()
		var wg sync.WaitGroup
		var werr error
		wg.Go(func() { werr = d.RunWorker(wctx) })
		deadline := time.Now().Add(2 * time.Minute)
		for {
			n, status, err := observe()
			if err != nil {
				return err
			}
			if (kill && n >= batchKillAfter) || (!kill && status == batchDone) {
				break
			}
			if kill && status == batchDone {
				return errors.New("batch finished before the kill point; the kill proves nothing")
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("stuck at %d codes (%s)", n, status)
			}
			time.Sleep(time.Millisecond)
		}
		cancel()
		wg.Wait()
		if werr != nil && !errors.Is(werr, context.Canceled) {
			return fmt.Errorf("worker: %w", werr)
		}
		return nil
	}
	if err := run(true); err != nil {
		return fmt.Errorf("first run: %w", err)
	}
	if n, status, err := observe(); err != nil || status == batchDone || n >= batchSize {
		return fmt.Errorf("after the kill the batch reads %d codes, %q, %v; want an unfinished batch", n, status, err)
	}
	if err := run(false); err != nil {
		return fmt.Errorf("resumed run: %w", err)
	}
	codes, err := d.Codes(ctx, id)
	if err != nil {
		return fmt.Errorf("list codes: %w", err)
	}
	seen := make(map[string]bool, len(codes))
	for _, c := range codes {
		if seen[c] {
			return fmt.Errorf("code %q issued twice", c)
		}
		seen[c] = true
	}
	if len(codes) != batchSize || last != batchSize {
		return fmt.Errorf("batch holds %d codes and reports %d, want %d", len(codes), last, batchSize)
	}
	return nil
}

// CASE-D8-E2E-BATCH
func TestHundredThousandCodesResumeEndToEnd(t *testing.T) {
	t.Run("fake", func(t *testing.T) {
		if err := runBatchScenario(t.Context(), newFakeBatch(fakeBatchFaults{})); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("rejects", func(t *testing.T) {
		for name, f := range map[string]fakeBatchFaults{
			"restart from zero":            {restartFromZero: true},
			"checkpoint before the insert": {checkpointFirst: true},
		} {
			if err := runBatchScenario(t.Context(), newFakeBatch(f)); err == nil {
				t.Errorf("%s: scenario passed a faulty store", name)
			} else {
				t.Logf("%s: %v", name, err)
			}
		}
	})
	t.Run("store", func(t *testing.T) {
		if err := runBatchScenario(t.Context(), realBatchDriver(t)); err != nil {
			t.Fatal(err)
		}
	})
}

type fakeBatchFaults struct{ restartFromZero, checkpointFirst bool }

// fakeBatch commits codes in chunks of 1,000; each chunk inserts its codes and advances the
// checkpoint together, as one transaction; with checkpointFirst the checkpoint commits first, so a
// kill loses the chunk in flight. The worker commits one chunk per progress read, so the kill
// point does not depend on machine load.
type fakeBatch struct {
	faults   fakeBatchFaults
	mu       sync.Mutex
	count    int
	done     int
	codes    []string
	status   string
	observed chan struct{}
}

const fakeChunk = 1000

func newFakeBatch(f fakeBatchFaults) *fakeBatch {
	return &fakeBatch{faults: f, observed: make(chan struct{}, 1)}
}

func (d *fakeBatch) StartBatch(_ context.Context, count int) (string, error) {
	d.count, d.status = count, "running"
	return "batch-1", nil
}

func (d *fakeBatch) RunWorker(ctx context.Context) error {
	d.mu.Lock()
	next := d.done
	if d.faults.restartFromZero {
		next = 0
	}
	d.mu.Unlock()
	for ; next < d.count; next += fakeChunk {
		chunk := make([]string, 0, fakeChunk)
		for i := next; i < min(next+fakeChunk, d.count); i++ {
			chunk = append(chunk, fmt.Sprintf("D8-%06d", i))
		}
		if d.faults.checkpointFirst { // the checkpoint commits apart from, and before, the insert
			d.mu.Lock()
			d.done = max(d.done, next+len(chunk))
			d.mu.Unlock()
		}
		select {
		case <-d.observed:
		case <-ctx.Done():
			return ctx.Err()
		}
		d.mu.Lock()
		d.codes = append(d.codes, chunk...)
		d.done = max(d.done, next+len(chunk))
		d.mu.Unlock()
	}
	d.mu.Lock()
	d.status = batchDone
	d.mu.Unlock()
	return nil
}

func (d *fakeBatch) Progress(context.Context, string) (int, string, error) {
	select {
	case d.observed <- struct{}{}:
	default:
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.done, d.status, nil
}

func (d *fakeBatch) Codes(context.Context, string) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.codes...), nil
}

func realBatchDriver(t *testing.T) BatchDriver {
	t.Helper()
	return &storeBatch{s: startStore(t), t: t}
}

// storeBatch drives the batch scenario through a running store: the batch is queued on the
// Admin API (the public API registers the same operation), the worker is the Jobs process as
// merqa-server runs it (jobs.Run, killed by cancelling its context), and progress and codes are
// read back over HTTP. Batch IDs are "<rule>/<batch>".
type storeBatch struct {
	s *store
	t *testing.T
}

func (d *storeBatch) StartBatch(_ context.Context, count int) (string, error) {
	id, _, err := d.s.rule(map[string]any{"title": "Batch codes", "method": "code",
		"definition": map[string]any{"version": 1, "action": map[string]any{"kind": "percent", "basis_points": 500}}})
	if err != nil {
		return "", err
	}
	var batch struct {
		ID int64 `json:"id"`
	}
	if err := d.s.adminCall("POST", fmt.Sprintf("discount-rules/%d/code-batches", id), map[string]any{"total": count, "length": 10, "prefix": "D8-"}, &batch); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d/%d", id, batch.ID), nil
}

func (d *storeBatch) RunWorker(ctx context.Context) error {
	var generated, attempt int
	_ = d.s.db.QueryRow(context.Background(), `SELECT b.generated, coalesce(j.attempt, 0) FROM commerce.discount_code_batches b
	        LEFT JOIN river_job j ON j.kind = 'discount_codes' AND (j.args->>'batch_id')::bigint = b.id ORDER BY b.id DESC LIMIT 1`).Scan(&generated, &attempt)
	d.t.Logf("worker starts with %d codes committed, job attempt %d", generated, attempt)
	return jobs.Run(ctx, func(func(context.Context) error) {})
}

func (d *storeBatch) Progress(_ context.Context, batch string) (int, string, error) {
	rule, id, _ := strings.Cut(batch, "/")
	var out struct {
		Generated int    `json:"generated"`
		Status    string `json:"status"`
	}
	err := d.s.adminCall("GET", "discount-rules/"+rule+"/code-batches/"+id, nil, &out)
	return out.Generated, out.Status, err
}

func (d *storeBatch) Codes(_ context.Context, batch string) ([]string, error) {
	rule, _, _ := strings.Cut(batch, "/")
	var codes []string
	for after := int64(0); ; {
		var page []struct {
			ID   int64  `json:"id"`
			Code string `json:"code"`
		}
		if err := d.s.adminCall("GET", fmt.Sprintf("discount-rules/%s/codes?after_id=%d&limit=100", rule, after), nil, &page); err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return codes, nil
		}
		for _, c := range page {
			codes = append(codes, c.Code)
		}
		after = page[len(page)-1].ID
	}
}
