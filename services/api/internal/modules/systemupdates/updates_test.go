package systemupdates

import (
	"os"
	"sync"
	"testing"
	"time"
)

func TestUpdateCommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MERQA_UPDATE_DIR", dir)
	if err := os.Mkdir(dir+"/inbox", 0700); err != nil {
		t.Fatal(err)
	}
	write := func(phase string) {
		if err := os.WriteFile(dir+"/state.json", []byte(`{"phase":"`+phase+`","current":"1.0.0","latest":"1.1.0","revision":"abc"}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("idle")
	yes, no := true, false
	for _, c := range []Command{{Action: "install", Version: "0.9.0"}, {Action: "check", Version: "other"}, {Action: "preferences", Checks: &no, Automatic: &yes}, {Action: "preferences"}, {Action: "cancel"}, {Action: "schedule", Version: "1.1.0", ScheduledAt: "bad"}, {Action: "schedule", Version: "1.1.0", ScheduledAt: time.Now().Add(-time.Hour).Format(time.RFC3339)}} {
		if _, err := Request(&c); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
	if err := os.WriteFile(dir+"/state.json", []byte(`{"phase":"failed","current":"1.0.0","latest":"1.1.0","revision":"abc","error":"recovery_failed"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := Request(&Command{Action: "check"}); e != ErrConflict {
		t.Fatal(e)
	}
	write("starting")
	if _, e := Request(&Command{Action: "check"}); e != ErrConflict {
		t.Fatal(e)
	}
	write("idle")
	var wg sync.WaitGroup
	results := make(chan error, 12)
	for range cap(results) {
		wg.Go(func() {
			_, e := Request(&Command{Action: "schedule", Version: "1.1.0", ScheduledAt: time.Now().Add(time.Hour).Format(time.RFC3339)})
			results <- e
		})
	}
	wg.Wait()
	close(results)
	accepted := 0
	for e := range results {
		if e == nil {
			accepted++
		} else if e != ErrConflict {
			t.Fatal(e)
		}
	}
	if accepted != 1 {
		t.Fatal(accepted)
	}
	if s, e := Request(nil); e != nil || s.Phase != "queued" {
		t.Fatal(s, e)
	}
	if e := os.Remove(dir + "/inbox/request"); e != nil {
		t.Fatal(e)
	}
	write("scheduled")
	if _, e := Request(&Command{Action: "install", Version: "1.1.0"}); e != ErrConflict {
		t.Fatal(e)
	}
	if _, e := Request(&Command{Action: "cancel"}); e != nil {
		t.Fatal(e)
	}
}
