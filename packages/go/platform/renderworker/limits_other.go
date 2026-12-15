//go:build !linux

package renderworker

// measures: this platform cannot tell what a worker holds.
const measures = false

// limit applies the kernel limits of limits_linux.go where they exist. Other
// systems are development machines: the pool's wall time and the engine's
// budgets still bound a render there.
func limit(uint64, int64) error { return nil }

func held(int) int64 { return -1 }
