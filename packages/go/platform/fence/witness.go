package fence

import (
	"errors"
	"os"
)

// A witness is one file per lease holder, exclusively locked with flock for
// the holder's whole life and inherited by its supervised children. The kernel
// drops the lock only when every process holding the file has exited, so a
// later process that obtains the lock on that very file has proof the holder
// is gone and need not wait for the lease to expire.
//
// The proof only counts on the kernel that issued the lock. Each file records
// the boot id, device and inode it was created with; a copy, a restore, a
// network share or another machine never matches all three and falls back to
// the lease expiry.

var errNoWitness = errors.New("runtime lease witness unavailable")

type witness struct {
	holder string
	file   *os.File
}

// Witness publishes this lease's liveness in dir. Call it before Acquire. On
// error the lease works as before: a successor waits for expiry.
func (l *Lease) Witness(dir string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.witnessDir != "" {
		return errors.New("runtime lease witness already published")
	}
	if l.slots[0].Epoch != 0 {
		return errors.New("runtime lease witness must precede acquisition")
	}
	var made []witness
	for _, s := range l.slots {
		f, err := createWitness(dir, s.Holder)
		if err != nil {
			for _, w := range made {
				_ = os.Remove(witnessPath(dir, w.holder))
				_ = w.file.Close()
			}
			return err
		}
		made = append(made, witness{s.Holder, f})
	}
	l.witnessDir, l.own = dir, made
	return nil
}

// WitnessSupported reports whether dir is on a file system where a witness is
// proof: a local one, on Linux.
func WitnessSupported(dir string) bool { return witnessSupported(dir) }

// Witnessed reports whether this lease can recognise an exited holder.
func (l *Lease) Witnessed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.witnessDir != ""
}

// WitnessFiles are inherited by supervised children, so the proof of exit
// covers the whole instance and not only its parent process.
func (l *Lease) WitnessFiles() []*os.File {
	l.mu.Lock()
	defer l.mu.Unlock()
	files := make([]*os.File, 0, len(l.own))
	for _, w := range l.own {
		files = append(files, w.file)
	}
	return files
}

// ProveExited reports whether holder is newly proven to have exited. The next
// Acquire may then replace exactly that holder without waiting for expiry.
func (l *Lease) ProveExited(holder string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.witnessDir == "" || holder == "" {
		return false
	}
	for _, w := range l.exited {
		if w.holder == holder {
			return false
		}
	}
	f, err := lockExitedWitness(l.witnessDir, holder)
	if err != nil {
		return false
	}
	l.exited = append(l.exited, witness{holder, f})
	return true
}

func (l *Lease) exitedHolders() []string {
	holders := make([]string, 0, len(l.exited))
	for _, w := range l.exited {
		holders = append(holders, w.holder)
	}
	return holders
}

// After a takeover the proven files have served their purpose. Other files
// nobody locks belong to instances that exited without a successor.
func (l *Lease) clearExited() {
	for _, w := range l.exited {
		_ = os.Remove(witnessPath(l.witnessDir, w.holder))
		_ = w.file.Close()
	}
	l.exited = nil
	if l.witnessDir != "" {
		sweepWitnesses(l.witnessDir)
	}
}

// removeWitness runs after a graceful release.
func (l *Lease) removeWitness() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, w := range l.own {
		_ = os.Remove(witnessPath(l.witnessDir, w.holder))
		_ = w.file.Close()
	}
	l.own = nil
}
