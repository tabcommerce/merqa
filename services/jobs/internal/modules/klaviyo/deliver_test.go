package klaviyo

import (
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"io"
	"net/http"
	"strings"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"testing"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func (rt transport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }
func exercise(t *testing.T, codes []int) {
	s := fixture(t)
	ctx := t.Context()
	if _, err := s.DB.Exec(ctx, "UPDATE commerce.customers SET accepts_marketing=true"); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	for range 2 {
		if err := s.Consume(ctx, event(s, id)); err != nil {
			t.Fatal(err)
		}
	}
	// Crash after the lease commits. Reclaim the expired lease with a fresh worker.
	if _, err := sqlc.New(s.DB).ClaimKlaviyo(ctx, id); err != nil {
		t.Fatal(err)
	}
	work := &Service{DB: s.DB, Key: s.Key}
	calls := 0
	work.Client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/profile-import" {
			t.Fatal(r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "subscriptions") {
			t.Fatal("subscription leaked")
		}
		code := codes[calls]
		calls++
		return &http.Response{StatusCode: code, Header: http.Header{"Retry-After": []string{"180"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	job := &river.Job[Args]{Args: Args{id}}
	for _, code := range codes {
		if _, err := s.DB.Exec(ctx, "UPDATE klaviyo_deliveries SET next_attempt_at=now() WHERE event_id=$1", id); err != nil {
			t.Fatal(err)
		}
		err := work.Work(ctx, job)
		var state string
		var next time.Time
		if e := s.DB.QueryRow(ctx, "SELECT status,next_attempt_at FROM klaviyo_deliveries WHERE event_id=$1", id).Scan(&state, &next); e != nil {
			t.Fatal(e)
		}
		switch {
		case code == 429 || code >= 500:
			if err == nil || state != "retrying" || time.Until(next) < time.Second {
				t.Fatalf("retry %s %v", state, err)
			}
			if code == 429 && time.Until(next) < 179*time.Second {
				t.Fatal("ignored Retry-After")
			}
		case code >= 400:
			if err != nil || state != "dead" {
				t.Fatalf("permanent %s %v", state, err)
			}
		default:
			if err != nil || state != "delivered" {
				t.Fatalf("success %s %v", state, err)
			}
		}
	}
	if err := work.Work(ctx, job); err != nil || calls != len(codes) {
		t.Fatal("replayed terminal event", err)
	}
}
func TestRetriesHonourRetryAfterAndResumeAfterCrash(t *testing.T) { exercise(t, []int{503, 429, 202}) }
func TestPermanentErrorsGoDead(t *testing.T)                      { exercise(t, []int{400}) }
