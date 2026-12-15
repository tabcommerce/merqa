package imports

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// contractTable returns the rows of the table under heading whose first column is titled
// column, keyed by the code in that column, with the row's last cell as the value.
func contractTable(t *testing.T, heading, column string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("../../../../../packages/contracts/imports.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(raw), "\n"+heading+"\n")
	if !found {
		t.Fatalf("the contract has no %q section", heading)
	}
	_, table, found := strings.Cut(section, "\n| "+column+" |")
	if !found {
		t.Fatalf("%q has no %q table", heading, column)
	}
	rows := map[string]string{}
	for _, line := range strings.Split(table, "\n")[2:] {
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			break
		}
		rows[strings.Trim(strings.TrimSpace(cells[1]), "`")] = strings.TrimSpace(cells[len(cells)-2])
	}
	return rows
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

func TestJobStatusMatchesTheContract(t *testing.T) {
	// Every state and exit the contract lists is what the job does, and nothing else.
	exit := regexp.MustCompile("`(\\w+)` → ((?:`\\w+`(?: / )?)+)")
	documented := map[string]map[string][]string{}
	for state, cell := range contractTable(t, "## Job status", "State") {
		documented[state] = map[string][]string{}
		for _, m := range exit.FindAllStringSubmatch(cell, -1) {
			documented[state][m[1]] = strings.Split(strings.ReplaceAll(m[2], "`", ""), " / ")
		}
	}
	if !slices.Equal(sortedKeys(documented), sortedKeys(jobExits)) {
		t.Fatalf("contract states %v, job states %v", sortedKeys(documented), sortedKeys(jobExits))
	}
	for state, exits := range jobExits {
		if !maps.EqualFunc(exits, documented[state], func(a, b []string) bool { return slices.Equal(a, b) }) {
			t.Errorf("%s exits: job %v, contract %v", state, exits, documented[state])
		}
	}

	// Each state serializes to the documented fields, and only its exits are accepted.
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	for state, exits := range jobExits {
		for _, command := range []string{"advance", "stop", "resume"} {
			job := newPreviewJob(uuid.New(), now)
			job.State = state
			if state == JobFailed {
				job.ErrorClass = SourceTimeout
			}
			err := job.apply(command)
			to, allowed := exits[command]
			switch {
			case !allowed && (!errors.Is(err, ErrJobState) || job.State != state):
				t.Errorf("%s accepts %s: %v, now %s", state, command, err, job.State)
			case allowed && err != nil:
				t.Errorf("%s refuses %s: %v", state, command, err)
			case allowed && command != "advance" && (job.State != to[0] || job.ErrorClass != ""):
				t.Errorf("%s --%s--> %s (%q), want %s", state, command, job.State, job.ErrorClass, to[0])
			}
		}
		job := newPreviewJob(uuid.New(), now)
		job.State = state
		if state == JobCompleted {
			job.finish(now, "") // not finished: resources are pending
			for i := range job.Resources {
				job.Resources[i].State = ResourceCompleted
			}
			job.State = JobRunning
			job.finish(now, "")
		}
		if state == JobFailed {
			job.State = JobRunning
			job.finish(now, SourceUnavailable)
		}
		if job.State != state {
			t.Fatalf("finish reached %s, want %s", job.State, state)
		}
		raw, err := json.Marshal(job)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		var back Job
		if err = json.Unmarshal(raw, &fields); err != nil || json.Unmarshal(raw, &back) != nil {
			t.Fatal(err)
		}
		delete(fields, "scan") // working state, not part of the status
		if got := sortedKeys(fields); !slices.Equal(got, []string{"error_class", "finished_at", "id", "issues", "kind", "resources", "started_at", "state"}) {
			t.Errorf("%s serializes %v", state, got)
		}
		if back.State != state || back.Kind != JobPreview || len(back.Resources) != len(SourceResources) || (back.FinishedAt != nil) != (state == JobCompleted) || (back.ErrorClass != "") != (state == JobFailed) {
			t.Errorf("%s does not survive storage: %s", state, raw)
		}
	}

	// The contract names every source error class, resource, issue code and session state the module has.
	for _, table := range []struct {
		heading, column string
		want            []string
	}{
		{"### Source errors", "Class", []string{SourceURLInvalid, SourceUnreachable, SourceTimeout, SourceRedirected, SourceReaderMissing, SourcePairingRejected, SourceGuardUnavailable, SourceUnavailable, SourceInvalid, SourceUnsupported}},
		{"## Preview", "Resource", SourceResources},
		{"## Preview", "Issue", []string{IssueNestedCategories, IssueDuplicateTermSlugs, IssueSeveralCategoryBranches, IssueTermCheckTruncated}},
		{"## Migration session", "Session state", []string{SessionPairing, SessionConnected, SessionExpired}},
	} {
		if got, want := sortedKeys(contractTable(t, table.heading, table.column)), slices.Sorted(slices.Values(table.want)); !slices.Equal(got, want) {
			t.Errorf("%s lists %v, the module has %v", table.heading, got, want)
		}
	}
}
