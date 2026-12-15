package payments

import (
	"encoding/json"
	"time"
)

// This is an internal versioned PG checkpoint. Every field that influences
// Next or comparison of an outstanding lease survives a process restart.
type checkpoint struct {
	Challenged, NeedsConfirmation  bool
	Schema                         int
	Attempt                        Attempt
	Version                        uint64
	Funds                          Funds
	Native                         Native
	Holds                          Holds
	Accepted, Approved, Renewed    bool
	CaptureAcknowledged            bool
	Projected                      Operation
	ProviderReadDue, CancelOpen    bool
	Work                           Work
	ProviderPending, NativePending Command
	ProviderRetry, NativeRetry     Command
}

func (l Ledger) Checkpoint() ([]byte, error) {
	return json.Marshal(checkpoint{l.challenged, l.needsConfirmation, 1, l.attempt, l.version, l.funds, l.native, l.holds, l.accepted, l.approved, l.renewed, l.captureAcknowledged, l.projected, l.providerReadDue, l.cancelOpen, l.work, l.providerPending, l.nativePending, l.providerRetry, l.nativeRetry})
}

func Restore(a Attempt, raw []byte) (Ledger, error) {
	l, err := New(a)
	if err != nil {
		return Ledger{}, err
	}
	var c checkpoint
	if json.Unmarshal(raw, &c) != nil || c.Schema != 1 || !c.Attempt.same(a) || c.Version == 0 {
		return Ledger{}, ErrConflict
	}
	for _, cmd := range []Command{c.Work.Command, c.ProviderPending, c.NativePending, c.ProviderRetry, c.NativeRetry} {
		if cmd.ID != "" && (!cmd.Attempt.same(a) || cmd.Digest == "" || cmd.ExpectedVersion >= c.Version) {
			return Ledger{}, ErrConflict
		}
	}
	if c.Work.Command.ID != "" && (c.Work.Version != c.Version || c.Work.Until.IsZero() || !c.Work.Command.same(c.ProviderPending) && !c.Work.Command.same(c.NativePending)) {
		return Ledger{}, ErrConflict
	}
	l.challenged, l.needsConfirmation = c.Challenged, c.NeedsConfirmation
	l.version, l.funds, l.native, l.holds = c.Version, c.Funds, c.Native, c.Holds
	l.accepted, l.approved, l.renewed, l.captureAcknowledged = c.Accepted, c.Approved, c.Renewed, c.CaptureAcknowledged
	l.projected, l.providerReadDue, l.cancelOpen = c.Projected, c.ProviderReadDue, c.CancelOpen
	l.work, l.providerPending, l.nativePending, l.providerRetry, l.nativeRetry = c.Work, c.ProviderPending, c.NativePending, c.ProviderRetry, c.NativeRetry
	return l, nil
}

// OriginalCommand returns the immutable identity to look up after uncertainty,
// or to reuse after a conclusive not-applied observation.
func (l Ledger) OriginalCommand(next Operation) (Command, bool) {
	pending, retry, _ := l.slot(next)
	if pending.ID != "" {
		return *pending, true
	}
	if retry.ID != "" && retry.Operation == next {
		return *retry, true
	}
	return Command{}, false
}

// ExpireUncharged retires an expired checkout only after the journal proved
// there has never been a financial dispatch. Pending native reads settle first.
func (l *Ledger) ExpireUncharged(now time.Time) error {
	if now.Before(l.attempt.ExpiresAt) || l.Next(now) != Cancel {
		return ErrConflict
	}
	return l.retireUncharged()
}

// RefuseUncharged terminates an unpaid reserved order whose policy changed.
// The journal caller must also prove no financial dispatch under the attempt lock.
func (l *Ledger) RefuseUncharged(now time.Time) error {
	if l.Next(now) != Charge || l.native.Stock != Reserved || l.native.Woo != Pending {
		return ErrConflict
	}
	return l.retireUncharged()
}

func (l *Ledger) retireUncharged() error {
	if l.funds != Unpaid || l.providerPending.ID != "" || l.providerRetry.ID != "" || l.nativePending.ID != "" || l.work.Command.ID != "" {
		return ErrConflict
	}
	l.funds = Cancelled
	l.version++
	return nil
}
