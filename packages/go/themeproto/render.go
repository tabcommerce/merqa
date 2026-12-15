package themeproto

import (
	"time"
)

// Limits is the render budget every entry point shares (architecture §5.5).
type Limits struct {
	// Timeout is the wall time of one render; MaxSteps its tag executions and
	// loop iterations; MaxOutputBytes the page and every captured piece of
	// it; MaxBuiltBytes all the values its filters build together.
	Timeout        time.Duration
	MaxSteps       int64
	MaxOutputBytes int
	MaxBuiltBytes  int64
}

// DefaultLimits bounds one page render. A page writes at most 4 MiB, so 64
// MiB of filter results is far beyond what a real theme builds and well
// within what one worker may hold (renderworker.DefaultWorkerBytes).
var DefaultLimits = Limits{
	Timeout:        2 * time.Second,
	MaxSteps:       2_000_000,
	MaxOutputBytes: 4 << 20,
	MaxBuiltBytes:  64 << 20,
}
