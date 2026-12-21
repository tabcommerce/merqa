package imports

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Session states. A session is the store's one pairing with a read-only source.
const (
	SessionPairing   = "pairing"   // the owner has not completed authorization
	SessionConnected = "connected" // an authenticated read of the source succeeded
	SessionExpired   = "expired"   // idle too long: the key, the address and the preview were destroyed
)

// Job states (packages/contracts/imports.md "Job status"). Completed is the only state without
// an exit; a stopped or failed job resumes at its saved cursor.
const (
	JobRunning   = "running"
	JobStopped   = "stopped"
	JobCompleted = "completed"
	JobFailed    = "failed"
)

// Resource states inside a job.
const (
	ResourcePending   = "pending"
	ResourceRunning   = "running"
	ResourceCompleted = "completed"
)

const JobPreview = "preview"

// ErrJobState: the command is not an exit of the job's current state.
var ErrJobState = errors.New("import job is not in a state that allows this")

// Session is a migration session as the owner sees it. It never carries the private key.
type Session struct {
	ID               uuid.UUID
	Revision         int64
	SourceKind       string
	State            string
	AuthorizationURL string `json:"-"`

	SourceURL string
	// SourceID changes whenever a different source is connected.
	SourceID  uuid.UUID
	Job       *Job
	CreatedAt time.Time
	UpdatedAt time.Time
	// ExpiresAt is when an untouched session is destroyed. Zero once expired.
	ExpiresAt time.Time
}

// Job is one unit of migration work and its progress. Preview is the only kind until the write
// side exists; an import job reports through the same fields.
type Job struct {
	Sitemap map[string]bool `json:"sitemap,omitempty"`
	// Definition IDs and revisions created during this product scan. Never
	// promote a preexisting merchant definition by matching its name alone.
	CreatedSpecifications map[int64]int64        `json:"created_specifications,omitempty"`
	AttributeTerms        map[int64]taxonomyTerm `json:"attribute_terms,omitempty"`
	OptionPlans           map[string]*optionPlan `json:"option_plans,omitempty"`
	Report                *ReconciliationReport  `json:"report,omitempty"`
	// Persisted only until product memberships have been resolved across pages.
	Terms   []json.RawMessage `json:"source_categories,omitempty"`
	Retries int               `json:"source_retries,omitempty"`

	ID         uuid.UUID      `json:"id"`
	Kind       string         `json:"kind"`
	State      string         `json:"state"`
	ErrorClass string         `json:"error_class"`
	StartedAt  time.Time      `json:"started_at"`
	FinishedAt *time.Time     `json:"finished_at"`
	Resources  []JobResource  `json:"resources"`
	Issues     []PreviewIssue `json:"issues"`
	// Scan is what later pages are checked against. It is working state, not part of the status.
	Scan *previewScan `json:"scan,omitempty"`
}

// JobResource is the progress of one source resource: how many records were read and a few of them.
type JobResource struct {
	Resource  string           `json:"resource"`
	State     string           `json:"state"`
	Count     int64            `json:"count"`
	Breakdown map[string]int64 `json:"breakdown"`
	Samples   []PreviewSample  `json:"samples"`
	After     string           `json:"after,omitempty"`
	// Cursor identifies the last source item or variation parent.
	Cursor    int64 `json:"cursor"`
	MenuOrder int64 `json:"menu_order,omitempty"`
}

func newPreviewJob(id uuid.UUID, now time.Time) *Job {
	job := &Job{ID: id, Kind: JobPreview, State: JobRunning, StartedAt: now, Issues: []PreviewIssue{}, Scan: &previewScan{}}
	for _, resource := range SourceResources {
		job.Resources = append(job.Resources, JobResource{Resource: resource, State: ResourcePending, Breakdown: map[string]int64{}, Samples: []PreviewSample{}})
	}
	return job
}

// jobExits lists, per state, the commands that leave it and where they lead. Advance decides its
// own destination among the three it can reach.
var jobExits = map[string]map[string][]string{
	JobRunning:   {"advance": {JobRunning, JobCompleted, JobFailed}, "stop": {JobStopped}},
	JobStopped:   {"resume": {JobRunning}},
	JobFailed:    {"resume": {JobRunning}},
	JobCompleted: {},
}

// apply moves the job along command, or refuses with ErrJobState. Advance leaves the state to its caller.
func (j *Job) apply(command string) error {
	to, ok := jobExits[j.State][command]
	if !ok {
		return ErrJobState
	}
	if command != "advance" {
		j.State, j.ErrorClass = to[0], ""
	}
	return nil
}

// current is the resource the next page belongs to, or nil when every resource is read.
func (j *Job) current() *JobResource {
	for i := range j.Resources {
		if j.Resources[i].State != ResourceCompleted {
			return &j.Resources[i]
		}
	}
	return nil
}

// finish records the outcome of an advance.
func (j *Job) finish(now time.Time, failure string) {
	switch {
	case failure != "":
		j.State, j.ErrorClass = JobFailed, failure
	case j.current() == nil:
		j.State, j.FinishedAt, j.Scan = JobCompleted, &now, nil
	}
}
