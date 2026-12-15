package riverqueue

import (
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// PeriodicArgs identifies a unique periodic sweep in River.
type PeriodicArgs struct {
	Name string `json:"name" river:"unique"`
}

func (PeriodicArgs) Kind() string { return "periodic_sweep" }
func PeriodicOptions() *river.InsertOpts {
	return &river.InsertOpts{Queue: "periodic", MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}
}
