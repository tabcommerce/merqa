// Package fence guards background database commits across instance takeovers.
package fence

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrLost = errors.New("runtime lease lost")

// LostError identifies the slot and epoch that this process can no longer use.
type LostError struct {
	Slot  string
	Epoch int64
}

func (e *LostError) Error() string {
	return fmt.Sprintf("%s: slot %s epoch %d", ErrLost, e.Slot, e.Epoch)
}
func (e *LostError) Unwrap() error { return ErrLost }

// HeldError describes an occupied slot during initial acquisition.
type HeldError struct {
	Slot, Holder string
	Epoch        int64
	RetryAfter   time.Duration
}

func (e *HeldError) Error() string {
	return fmt.Sprintf("runtime lease held: slot %s epoch %d", e.Slot, e.Epoch)
}
func (e *HeldError) Unwrap() error { return ErrLost }

// Database-local transaction locks serialize connection admission with takeover.
// Established sessions hold no lock between transactions or while doing work.
const admissionLock int64 = 0x6d65727161466e63

type Ownership struct {
	Slot, Holder string
	Epoch        int64
}
type Lease struct {
	db       *pgxpool.Pool
	slots    []Ownership
	duration time.Duration
	mu       sync.Mutex
	renewAt  time.Time
	lost     error
	// Liveness witness, see witness.go.
	witnessDir  string
	own, exited []witness
}

func New(db *pgxpool.Pool, duration time.Duration) *Lease { return ForRole(db, duration, "worker") }
func ForRole(db *pgxpool.Pool, duration time.Duration, role string) *Lease {
	names := []string{role}
	if role == "all" {
		names = []string{"web", "worker"}
	}
	l := &Lease{db: db, duration: duration}
	for _, name := range names {
		l.slots = append(l.slots, Ownership{Slot: name, Holder: uuid.NewString()})
	}
	return l
}

// A restricted owner sees redacted pg_stat_activity rows for other logins.
// Verify the installed function and its effective role before publishing any epoch.
func checkRetirementAuthority(ctx context.Context, tx pgx.Tx) error {
	var ready bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (
 SELECT FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_roles r ON r.oid=p.proowner
 WHERE p.oid=pg_catalog.to_regprocedure('public.retire_runtime_sessions(text,text,bigint)')
 AND p.prosecdef AND r.rolname='merqa_runtime_fencer' AND NOT r.rolcanlogin AND NOT r.rolsuper
 AND pg_catalog.pg_has_role(r.oid,'pg_read_all_stats','USAGE')
 AND pg_catalog.pg_has_role(r.oid,'pg_signal_backend','USAGE')
 AND pg_catalog.has_function_privilege(r.oid,'pg_catalog.pg_terminate_backend(integer,bigint)','EXECUTE')
 AND pg_catalog.has_function_privilege(p.oid,'EXECUTE'))`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("runtime fencing authority check: %w", err)
	}
	if !ready {
		return errors.New("runtime fencing unavailable: expected SECURITY DEFINER owned by NOLOGIN merqa_runtime_fencer with pg_read_all_stats and pg_signal_backend")
	}
	return nil
}

func (l *Lease) Acquire(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lost != nil {
		return l.lost
	}
	if l.duration < time.Microsecond {
		return errors.New("invalid runtime lease duration")
	}
	// Admission or a conflicting explicit lease check must not hold startup
	// indefinitely. Any timeout rolls back this attempted handoff.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	next := append([]Ownership(nil), l.slots...)
	// Holders proven to have exited are replaced without waiting for expiry.
	// The match is on the holder itself: a different successor is never displaced.
	exited := l.exitedHolders()
	err := pgx.BeginTxFunc(ctx, l.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := checkRetirementAuthority(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SELECT pg_catalog.pg_advisory_xact_lock($1)", admissionLock); err != nil {
			return fmt.Errorf("runtime fencing: serialize session admission: %w", err)
		}
		for i, s := range next {
			if s.Epoch == 0 {
				if _, err := tx.Exec(ctx, "INSERT INTO public.runtime_lease(slot,holder,fence,expires_at) VALUES($1,'',0,'-infinity') ON CONFLICT DO NOTHING", s.Slot); err != nil {
					return err
				}
			}
			err := tx.QueryRow(ctx, `UPDATE public.runtime_lease SET holder=$1,
     fence=CASE WHEN holder=$1 THEN fence ELSE fence+1 END,expires_at=clock_timestamp()+$3::bigint*interval '1 microsecond'
     WHERE slot=$4 AND (($2::bigint=0 AND (expires_at<=clock_timestamp() OR holder=ANY($5::text[]))) OR (fence=$2 AND holder=$1)) RETURNING fence`, s.Holder, s.Epoch, l.duration.Microseconds(), s.Slot, exited).Scan(&next[i].Epoch)
			if errors.Is(err, pgx.ErrNoRows) {
				if s.Epoch != 0 {
					return &LostError{Slot: s.Slot, Epoch: s.Epoch}
				}
				held := &HeldError{Slot: s.Slot}
				var micros int64
				// A concurrent release may already have set expires_at to -infinity.
				err := tx.QueryRow(ctx, `SELECT fence, holder,
                    CASE WHEN expires_at > statement_timestamp() THEN
                        (extract(epoch FROM expires_at-statement_timestamp())*1000000)::bigint
                    ELSE 0 END
                    FROM public.runtime_lease WHERE slot=$1`, s.Slot).Scan(&held.Epoch, &held.Holder, &micros)
				if err != nil {
					return err
				}
				held.RetryAfter = time.Duration(micros) * time.Microsecond
				return held
			}
			if err != nil {
				return err
			}
		}
		for i, s := range next {
			if l.slots[i].Epoch != s.Epoch {
				if _, err := tx.Exec(ctx, "SELECT public.retire_runtime_sessions($1,$2,$3)", s.Slot, s.Holder, s.Epoch); err != nil {
					return fmt.Errorf("runtime fencing: retire prior %s sessions: %w", s.Slot, err)
				}
			}
		}
		return nil
	})
	if err != nil {
		var held *HeldError
		if errors.Is(err, ErrLost) && !errors.As(err, &held) {
			l.lost = err
		}
		return fmt.Errorf("acquire runtime fencing lease: %w", err)
	}
	l.slots = next
	l.renewAt = time.Now().Add(l.duration / 2)
	l.clearExited()
	return nil
}

func (l *Lease) Slots() []Ownership {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Ownership(nil), l.slots...)
}

type rowReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func validate(ctx context.Context, q rowReader, slots []Ownership, lock bool) error {
	sql := "SELECT true FROM public.runtime_lease WHERE holder=$1 AND fence=$2"
	if lock {
		sql += " AND expires_at>clock_timestamp() FOR SHARE"
	}
	for _, s := range slots {
		var ok bool
		err := q.QueryRow(ctx, sql, s.Holder, s.Epoch).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) {
			return &LostError{Slot: s.Slot, Epoch: s.Epoch}
		}
		if err != nil {
			return err
		}
	}
	return nil
}
func (l *Lease) Check(ctx context.Context, tx pgx.Tx) error {
	return validate(ctx, tx, l.Slots(), true)
}

// Attach tags the login before authentication and verifies ownership before
// returning each new connection. Payments only reads holder and fence.
func Attach(cfg *pgxpool.Config, slots []Ownership, onLost func(error)) {
	var names []string
	for _, s := range slots {
		names = append(names, s.Slot+":"+strconv.FormatInt(s.Epoch, 10))
	}
	cfg.ConnConfig.RuntimeParams["application_name"] = "merqa:" + strings.Join(names, ",")
	previous := cfg.AfterConnect
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		if previous != nil {
			if err := previous(ctx, c); err != nil {
				return err
			}
		}
		// Use a fresh READ COMMITTED snapshot after acquiring the lock: a
		// connection arriving during takeover must observe the published epoch.
		err := pgx.BeginTxFunc(ctx, c, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT pg_catalog.pg_advisory_xact_lock_shared($1)", admissionLock); err != nil {
				return err
			}
			return validate(ctx, tx, slots, false)
		})
		if errors.Is(err, ErrLost) {
			onLost(err)
		}
		return err
	}
}

type renewalKey struct{}

// IsRenewal identifies the lease metadata writes performed during pool checkout.
func IsRenewal(ctx context.Context) bool {
	return ctx.Value(renewalKey{}) != nil
}

// RenewOn uses the checked-out core connection, without a second acquisition.
// A stale instance never advances its epoch.
func (l *Lease) RenewOn(ctx context.Context, c *pgx.Conn) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lost != nil {
		return l.lost
	}
	if time.Now().Before(l.renewAt) {
		return nil
	}
	renewal := context.WithValue(ctx, renewalKey{}, true)
	err := pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
		for _, s := range l.slots {
			tag, err := tx.Exec(renewal, `UPDATE public.runtime_lease SET expires_at=clock_timestamp()+$3::bigint*interval '1 microsecond' WHERE holder=$1 AND fence=$2`, s.Holder, s.Epoch, l.duration.Microseconds())
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return &LostError{Slot: s.Slot, Epoch: s.Epoch}
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrLost) {
			l.lost = err
		}
		return err
	}
	l.renewAt = time.Now().Add(l.duration / 2)
	return nil
}

// ListenForRelease subscribes a dedicated connection during startup contention.
// The caller must retry Acquire after subscription and close the connection on takeover.
func (l *Lease) ListenForRelease(ctx context.Context) (*pgx.Conn, error) {
	c, err := l.db.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	listener := c.Hijack()
	if _, err = listener.Exec(ctx, "LISTEN merqa_runtime_release"); err != nil {
		_ = listener.Close(context.Background())
		return nil, err
	}
	return listener, nil
}

func (l *Lease) Release(ctx context.Context, db *pgxpool.Pool) error {
	// A takeover may disconnect the worker before its next lease check.
	// Report a missed epoch only after releasing any slots we still own.
	var lost error
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for _, s := range l.Slots() {
			tag, err := tx.Exec(ctx, `WITH released AS (
            UPDATE public.runtime_lease SET expires_at='-infinity' WHERE holder=$1 AND fence=$2 RETURNING slot
        ) SELECT pg_catalog.pg_notify('merqa_runtime_release',slot) FROM released`, s.Holder, s.Epoch)
			if err != nil {
				return fmt.Errorf("release runtime lease: %w", err)
			}
			if tag.RowsAffected() == 0 && lost == nil {
				lost = &LostError{Slot: s.Slot, Epoch: s.Epoch}
			}
		}
		return nil
	})
	if err == nil {
		l.removeWitness()
	}
	return errors.Join(lost, err)
}

type binding struct {
	lease *Lease
	lost  func(error)
}
type bindingKey struct{}

func WithLease(ctx context.Context, l *Lease, lost func(error)) context.Context {
	return context.WithValue(ctx, bindingKey{}, binding{l, lost})
}
func ConfigureCore(ctx context.Context, cfg *pgxpool.Config) {
	b, ok := ctx.Value(bindingKey{}).(binding)
	if !ok {
		return
	}
	Attach(cfg, b.lease.Slots(), b.lost)
	cfg.PrepareConn = func(ctx context.Context, c *pgx.Conn) (bool, error) {
		err := b.lease.RenewOn(ctx, c)
		if errors.Is(err, ErrLost) {
			b.lost(err)
		}
		return err == nil, err
	}
}
