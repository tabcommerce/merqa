//go:build !linux

package renderworker

import "runtime"

// ThisMachine knows only the CPU count here. The store and its render
// pool use the same memory fallback.
func ThisMachine() Machine { return Machine{CPUs: runtime.NumCPU()} }
