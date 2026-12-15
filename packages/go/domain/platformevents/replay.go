package platformevents

import "github.com/google/uuid"

// ReplayQueue is the River queue of replay jobs (Jobs works it).
const ReplayQueue = "event_replay"

// ReplayArgs asks Jobs to run a consumer group's handler again on one quarantined event, for an
// operator (docs/plan/2026-11-27-app-endpoint-limit-quarantine-replay.md). The consumer and event
// make the job unique while it waits or runs; the operator is carried for the log line (the audit
// entry is written with the request).
type ReplayArgs struct {
	Consumer string    `json:"consumer" river:"unique"`
	EventID  string    `json:"event_id" river:"unique"`
	StaffID  uuid.UUID `json:"staff_id"`
}

func (ReplayArgs) Kind() string { return "event_replay" }
