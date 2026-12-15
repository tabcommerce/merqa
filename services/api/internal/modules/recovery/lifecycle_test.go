package recovery

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/platform/pgtest"
)

func TestRecoveryCaptureAndSingleUse(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	source := nativesource.ID(store)
	now := time.Date(2026, 1, 3, 4, 0, 0, 0, time.UTC)
	l := lifecycle{db: db, now: func() time.Time { return now }}
	m := cartMutation{Committed: true, Store: store, Source: source, SessionHash: sha256.Sum256([]byte("session")), Revision: 1, At: now, Email: "Buyer@example.com", Lines: []cartLine{{ProductID: 10, Quantity: 1}}}
	parallel := func(mutations []cartMutation) {
		t.Helper()
		start, errs := make(chan struct{}), make(chan error, len(mutations))
		for _, in := range mutations {
			go func() { <-start; errs <- l.capture(ctx, in) }()
		}
		close(start)
		for range mutations {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
	}
	mutations := make([]cartMutation, 8)
	for i := range mutations {
		mutations[i] = m
		mutations[i].SessionHash = sha256.Sum256([]byte(fmt.Sprintf("session-%d", i)))
	}
	parallel(mutations)
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.recovery_generations WHERE state='active'`).Scan(&count); err != nil || count != 8 {
		t.Fatalf("distinct first captures: count=%d err=%v", count, err)
	}
	for i := range mutations {
		mutations[i] = m
		mutations[i].Revision = int64(i + 1)
		mutations[i].Lines = []cartLine{{ProductID: 10, Quantity: i + 1}}
	}
	parallel(mutations)
	var id uuid.UUID
	var quantity int
	if err := db.QueryRow(ctx, `SELECT id, (lines->0->>'quantity')::int, count(*) OVER () FROM commerce.recovery_generations WHERE source_id=$1 AND session_hash=$2`, source, m.SessionHash[:]).Scan(&id, &quantity, &count); err != nil || quantity != 8 || count != 1 {
		t.Fatalf("same-session latest cart: generations=%d quantity=%d err=%v", count, quantity, err)
	}
	ref := generationRef{store, source, id}
	version := func(want string) int64 {
		t.Helper()
		var state string
		var v int64
		if err := db.QueryRow(ctx, `SELECT state,version FROM commerce.recovery_generations WHERE source_id=$1 AND id=$2`, source, id).Scan(&state, &v); err != nil || state != want {
			t.Fatalf("want %s got %s err=%v", want, state, err)
		}
		return v
	}
	sweep := func() {
		t.Helper()
		if err := l.sweep(ctx, store); err != nil {
			t.Fatal(err)
		}
	}
	change := func() {
		t.Helper()
		m.Revision++
		m.At = now
		if err := l.capture(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	issue := func() [32]byte {
		t.Helper()
		token, err := l.issue(ctx, ref, version("abandoned"))
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	refused := func(r generationRef, token [32]byte) {
		t.Helper()
		if _, err := l.claim(ctx, r, token); !errors.Is(err, errUnavailable) {
			t.Fatalf("expected refusal, got %v", err)
		}
	}
	m.Revision = 8
	now = now.Add(59 * time.Minute)
	change()
	now = now.Add(59 * time.Minute)
	sweep()
	version("active")
	now = now.Add(time.Minute)
	sweep()
	first := issue()
	rotated := issue()
	refused(ref, first)
	peerDB := pgtest.IsolatedPool(t)
	peer := lifecycle{db: peerDB, now: l.now}
	if _, err := peer.claim(ctx, generationRef{pgtest.Store(t, peerDB), source, id}, rotated); !errors.Is(err, errUnavailable) {
		t.Fatalf("peer claimed recovery: %v", err)
	}
	refused(generationRef{store, uuid.New(), id}, rotated)
	m.Lines[0].Quantity++
	change()
	refused(ref, rotated)
	now = now.Add(time.Hour)
	sweep()
	token := issue()
	m.Email = "different@example.net"
	change()
	refused(ref, token)
	now = now.Add(time.Hour)
	sweep()
	token = issue()
	if err := l.revoke(ctx, ref, version("abandoned")); err != nil {
		t.Fatal(err)
	}
	refused(ref, token)
	token = issue()
	now = now.Add(72 * time.Hour)
	refused(ref, token)
	token = issue()
	type result struct {
		attempt uuid.UUID
		err     error
	}
	ch := make(chan result, 2)
	for range 2 {
		go func() { a, e := l.claim(ctx, ref, token); ch <- result{a, e} }()
	}
	a, b := <-ch, <-ch
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || a.attempt == uuid.Nil || !errors.Is(b.err, errUnavailable) {
		t.Fatalf("single-use claim: %v, %v", a.err, b.err)
	}
	now = now.Add(90 * time.Second)
	sweep()
	if _, err := l.issue(ctx, ref, version("interrupted")); !errors.Is(err, errUnavailable) {
		t.Fatalf("unknown outcome allowed issue: %v", err)
	}
	if err := l.confirmRollback(ctx, ref, uuid.New()); !errors.Is(err, errUnavailable) {
		t.Fatalf("wrong attempt: %v", err)
	}
	if err := l.confirmRollback(ctx, ref, a.attempt); err != nil {
		t.Fatal(err)
	}
	refused(ref, token)
	token = issue()
	m.Email = ""
	change()
	version("dismissed")
	refused(ref, token)
	m.Email = "buyer@example.com"
	change()
	var replacement uuid.UUID
	if err := db.QueryRow(ctx, `SELECT id FROM commerce.recovery_generations WHERE source_id=$1 AND session_hash=$2 AND state='active'`, source, m.SessionHash[:]).Scan(&replacement); err != nil || replacement == id {
		t.Fatalf("new generation after dismissal: %v", err)
	}
}

func TestRecoveryCaptureEligibilityAndRetention(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	source := nativesource.ID(store)
	created := time.Date(2026, 1, 3, 4, 0, 0, 0, time.UTC)
	now := created
	l := lifecycle{db: db, now: func() time.Time { return now }}
	m := cartMutation{Store: store, Source: source, SessionHash: sha256.Sum256([]byte("session")), At: now, Revision: 4, Email: "not an email", Committed: true, Lines: []cartLine{{ProductID: 11, Quantity: 1}}}
	capture := func() {
		t.Helper()
		if err := l.capture(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	counts := func(rows, heads int) {
		t.Helper()
		var r, h int
		err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM commerce.recovery_generations WHERE true),(SELECT count(*) FROM commerce.recovery_sessions WHERE true)`).Scan(&r, &h)
		if err != nil || r != rows || h != heads {
			t.Fatalf("rows=%d heads=%d err=%v; want %d/%d", r, h, err, rows, heads)
		}
	}
	capture()
	counts(0, 1)
	m.Email = "buyer@example.com"
	m.Revision = 3
	capture()
	counts(0, 1) // Late eligible cart cannot undo a newer clear.
	m.Revision = 5
	m.Committed = false
	capture()
	counts(0, 1)
	m.Committed = true
	capture()
	counts(1, 1)
	var ref generationRef
	ref.store, ref.source = store, source
	if err := db.QueryRow(ctx, `SELECT id FROM commerce.recovery_generations WHERE true`).Scan(&ref.id); err != nil {
		t.Fatal(err)
	}
	now = created.Add(28 * 24 * time.Hour)
	if err := l.sweep(ctx, store); err != nil {
		t.Fatal(err)
	}
	token, err := l.issue(ctx, ref, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = l.issue(ctx, ref, 2); !errors.Is(err, errUnavailable) {
		t.Fatalf("stale rotation: %v", err)
	}
	var digest []byte
	var expiry time.Time
	if err = db.QueryRow(ctx, `SELECT token_hash,token_until FROM commerce.recovery_generations WHERE id=$1`, ref.id).Scan(&digest, &expiry); err != nil {
		t.Fatal(err)
	}
	if want := sha256.Sum256(token[:]); len(digest) != len(want) || [32]byte(digest) != want || !expiry.Equal(created.Add(retention)) {
		t.Fatal("expected only token digest and deadline capped at generation expiry")
	}
	now = created.Add(retention)
	if _, err = l.claim(ctx, ref, token); !errors.Is(err, errUnavailable) {
		t.Fatalf("unswept expiry: %v", err)
	}
	if err = l.sweep(ctx, store); err != nil {
		t.Fatal(err)
	}
	counts(0, 0)
	capture()
	counts(0, 0) // No resurrection after the replay fence itself expires.
	m.At = now
	m.Revision++
	capture()
	counts(1, 1)
	m.Lines = nil
	m.Revision++
	capture()
	var state string
	if err := db.QueryRow(ctx, `SELECT state FROM commerce.recovery_generations WHERE true`).Scan(&state); err != nil || state != "dismissed" {
		t.Fatalf("empty cart: state=%s err=%v", state, err)
	}
}

func TestRecoveryNewerRevisionRevokesDespiteClockSkew(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	now := time.Date(2026, 1, 3, 4, 0, 0, 0, time.UTC)
	l := lifecycle{db: db, now: func() time.Time { return now }}
	store := pgtest.Store(t, db)
	m := cartMutation{Committed: true, Store: store, Source: nativesource.ID(store), SessionHash: sha256.Sum256([]byte("session")), Revision: 1, At: now, Email: "buyer@example.com", Lines: []cartLine{{ProductID: 1, Quantity: 1}}}
	if err := l.capture(ctx, m); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if err := l.sweep(ctx, m.Store); err != nil {
		t.Fatal(err)
	}
	ref := generationRef{store: m.Store, source: m.Source}
	if err := db.QueryRow(ctx, `SELECT id FROM commerce.recovery_generations WHERE true`).Scan(&ref.id); err != nil {
		t.Fatal(err)
	}
	token, err := l.issue(ctx, ref, 2)
	if err != nil {
		t.Fatal(err)
	}
	// A newer committed revision, delivered late from a writer whose clock
	// lagged. The higher cart revision, not wall-clock order, is authoritative.
	m.Revision++
	m.At = m.At.Add(-time.Second)
	m.Lines[0].Quantity++
	if err = l.capture(ctx, m); err != nil {
		t.Fatal(err)
	}
	if _, err = l.claim(ctx, ref, token); !errors.Is(err, errUnavailable) {
		t.Fatalf("previous cart link still usable after newer revision: %v", err)
	}
}

func TestRecoveryDetachedHistoryHasNoLiveCapability(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	now := time.Date(2026, 1, 3, 4, 0, 0, 0, time.UTC)
	l := lifecycle{db: db, now: func() time.Time { return now }}
	store := pgtest.Store(t, db)
	ref := generationRef{store, nativesource.ID(store), uuid.New()}
	for _, state := range []string{"active", "abandoned", "restoring", "interrupted"} {
		ref.id = uuid.New()
		session := sha256.Sum256([]byte("live cart session"))
		token := sha256.Sum256(ref.id[:])
		digest := sha256.Sum256(token[:])
		attempt := uuid.New()
		_, err := db.Exec(ctx, `INSERT INTO commerce.recovery_generations(source_id,id,email,lines,state,version,created_at,mutated_at,expires_at,session_hash,token_hash,token_until,attempt_id,lease_until)
VALUES($1,$2,'buyer@example.invalid','[{"product_id":3,"quantity":2}]',$3,7,$4,$4,$5,$6,CASE WHEN $3='abandoned' THEN $7::bytea END,CASE WHEN $3='abandoned' THEN $5::timestamptz END,CASE WHEN $3 IN ('restoring','interrupted') THEN $8::uuid END,CASE WHEN $3='restoring' THEN $4::timestamptz END)`, ref.source, ref.id, state, now.Add(-2*time.Hour), now.Add(retention), session[:], digest[:], attempt)
		if err != nil {
			t.Fatal(err)
		}
		// Copy only the ten portable fields, keeping a previously valid token/attempt for replay.
		_, err = db.Exec(ctx, `WITH archived AS (
  DELETE FROM commerce.recovery_generations WHERE source_id=$1 AND id=$2
  RETURNING source_id,id,email,lines,state,version,created_at,mutated_at,expires_at
) INSERT INTO commerce.recovery_generations(source_id,id,email,lines,state,version,created_at,mutated_at,expires_at)
SELECT * FROM archived`, ref.source, ref.id)
		if err != nil {
			t.Fatalf("detached %s: %v", state, err)
		}
		if _, err = l.issue(ctx, ref, 7); !errors.Is(err, errUnavailable) {
			t.Fatalf("detached %s allowed issue: %v", state, err)
		}
		if _, err = l.claim(ctx, ref, token); !errors.Is(err, errUnavailable) {
			t.Fatalf("detached %s allowed claim: %v", state, err)
		}
		if err = l.confirmRollback(ctx, ref, attempt); !errors.Is(err, errUnavailable) {
			t.Fatalf("detached %s resumed: %v", state, err)
		}
		if err = l.sweep(ctx, ref.store); err != nil {
			t.Fatal(err)
		}
		var unchanged bool
		if err = db.QueryRow(ctx, `SELECT state=$3 AND version=7 FROM commerce.recovery_generations WHERE source_id=$1 AND id=$2`, ref.source, ref.id, state).Scan(&unchanged); err != nil || !unchanged {
			t.Fatalf("detached %s advanced: %v", state, err)
		}
	}
	var deliveries int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM notification_deliveries WHERE true)+(SELECT count(*) FROM app_event_deliveries WHERE true)`).Scan(&deliveries); err != nil || deliveries != 0 {
		t.Fatalf("restored history created deliveries: %d, err=%v", deliveries, err)
	}
}
