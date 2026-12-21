package imports

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/imports/sourcetest"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// migration is one store's session service against the read-only sample site.
type migration struct {
	t       *testing.T
	db      *pgxpool.Pool
	service *Service
	actor   audit.Actor
	site    *sourcetest.Reader
	sealing *sealedbox.PrivateKey
	clock   time.Time
}

func newMigration(t *testing.T, extraCustomers int) *migration {
	t.Helper()
	db := pgtest.Pool(t)
	sealing, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	m := &migration{t: t, db: db, actor: audit.Actor{StoreID: pgtest.Store(t, db)}, site: sourcetest.New(t, extraCustomers), sealing: sealing, clock: time.Now()}
	m.service = New(Deps{AdminOrigin: "https://admin.example", DB: db, Sealing: sealing, SourceHTTP: &http.Client{Timeout: 400 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		PrivateSources: true, Now: func() time.Time { return m.clock }})
	return m
}

func (m *migration) must(s Session, err error) Session {
	m.t.Helper()
	if err != nil {
		m.t.Fatal(err)
	}
	return s
}

// connected opens a session and pairs it with the sample site.
func (m *migration) connected() Session {
	m.t.Helper()
	s := m.must(m.service.OpenSession(m.t.Context(), m.actor))
	return m.authorize(s)
}
func (m *migration) authorize(s Session) Session {
	m.t.Helper()
	pending := m.must(m.service.ConnectSource(m.t.Context(), m.actor, s.ID, s.Revision, m.site.URL+"/"))
	u, _ := url.Parse(pending.AuthorizationURL)
	if err := m.service.CompleteWoo(m.t.Context(), u.Query().Get("user_id"), "read", "ck_test", "cs_test"); err != nil {
		m.t.Fatal(err)
	}
	return m.must(m.service.CurrentSession(m.t.Context(), m.actor.StoreID))
}

// preview runs a preview to its end and returns the final session.
func (m *migration) preview(s Session) Session {
	m.t.Helper()
	s = m.must(m.service.StartPreview(m.t.Context(), m.actor, s.ID, s.Revision))
	for range 20 {
		if s.Job.State != JobRunning {
			return s
		}
		s = m.must(m.service.AdvanceJob(m.t.Context(), m.actor, s.ID, s.Job.ID, s.Revision))
	}
	m.t.Fatal("preview did not finish")
	return s
}

func (m *migration) row() (state, url string, sealed, job []byte, found bool) {
	m.t.Helper()
	err := m.db.QueryRow(m.t.Context(), "SELECT state,source_url,sealed_key,convert_to(cursor::text,'UTF8') FROM migrator_runs WHERE module='session'").Scan(&state, &url, &sealed, &job)
	if err != nil && !strings.Contains(err.Error(), "no rows") {
		m.t.Fatal(err)
	}
	return state, url, sealed, job, err == nil
}

func sourceClass(err error) string {
	var source *SourceError
	if errors.As(err, &source) {
		return source.Class
	}
	return ""
}

func TestSourceCredentialIsSealedAndDeletedWithTheSession(t *testing.T) {
	m := newMigration(t, 0)
	ctx := t.Context()
	opened := m.must(m.service.OpenSession(ctx, m.actor))
	if _, err := m.service.OpenSession(ctx, m.actor); !errors.Is(err, ErrSessionOpen) {
		t.Fatalf("second session: %v", err)
	}
	connected := m.authorize(opened)
	_, _, sealed, _, _ := m.row()
	seed, err := m.sealing.Open(sealed)
	if err != nil || !bytes.Contains(seed, []byte("cs_test")) || bytes.Contains(sealed, []byte("cs_test")) {
		t.Fatal("unsealed or missing credentials")
	}
	refused := m.service.CompleteWoo(ctx, "invalid", "read", "ck_test", "cs_test")
	if sourceClass(refused) != SourcePairingRejected {
		t.Fatal(refused)
	}
	shown, _ := json.Marshal(connected)
	for _, secret := range []string{"cs_test", base64.StdEncoding.EncodeToString(seed), base64.StdEncoding.EncodeToString(sealed)} {
		if bytes.Contains(shown, []byte(secret)) || strings.Contains(refused.Error(), secret) {
			t.Fatal("the private key left the module")
		}
	}
	if strings.Contains(refused.Error(), m.site.URL) {
		t.Fatal("the refusal echoes the source address")
	}

	// Ending the session deletes the key, the address and the preview with it.
	if err := m.service.EndSession(ctx, m.actor, connected.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, found := m.row(); found {
		t.Fatal("the ended session is still stored")
	}
	if _, err := m.service.CurrentSession(ctx, m.actor.StoreID); !errors.Is(err, ErrSessionMissing) {
		t.Fatalf("after end: %v", err)
	}
	if err := m.service.EndSession(ctx, m.actor, connected.ID); err != nil {
		t.Fatalf("ending twice: %v", err)
	}

	// An idle session loses its pairing on its own.
	idle := m.connected()
	m.clock = m.clock.Add(sessionIdle + time.Hour)
	expired := m.must(m.service.CurrentSession(ctx, m.actor.StoreID))
	state, url, sealed, job, _ := m.row()
	if expired.State != SessionExpired || expired.AuthorizationURL != "" || expired.SourceURL != "" || state != SessionExpired || url != "" || sealed != nil || string(job) != "{}" {
		t.Fatalf("expired session keeps its pairing: %+v %q %q %v %s", expired, state, url, sealed, job)
	}
	if _, err := m.service.StartPreview(ctx, m.actor, idle.ID, idle.Revision); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("command on an expired session: %v", err)
	}
	if again := m.must(m.service.OpenSession(ctx, m.actor)); again.State != SessionPairing || again.ID == idle.ID {
		t.Fatalf("an expired session is not replaced by a fresh pairing: %+v", again)
	}
	var events int
	if err := m.db.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE resource_type='import_session'").Scan(&events); err != nil || events != 8 {
		t.Fatalf("audit events: %d %v", events, err)
	}
}

func TestUnreachableUnsupportedAndExpiredSourcesFailClearly(t *testing.T) {
	m := newMigration(t, 150)
	ctx := t.Context()
	session := m.must(m.service.OpenSession(ctx, m.actor))

	answer := func(status int, contentType, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", contentType)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	const jsonType = "application/json"
	for name, c := range map[string]struct {
		url    string
		refuse http.HandlerFunc
		want   string
	}{
		"not a URL":           {url: "shop", want: SourceURLInvalid},
		"other scheme":        {url: "ftp://shop.example", want: SourceURLInvalid},
		"credentials in URL":  {url: "https://user:pass@shop.example", want: SourceURLInvalid},
		"query in URL":        {url: m.site.URL + "/?rest_route=/", want: SourceURLInvalid},
		"nothing listens":     {url: "http://127.0.0.1:1", want: SourceUnreachable},
		"no answer in time":   {refuse: func(http.ResponseWriter, *http.Request) { time.Sleep(time.Second) }, want: SourceTimeout},
		"redirect":            {refuse: func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "https://www.shop.example/", 301) }, want: SourceRedirected},
		"no reader route":     {refuse: answer(404, jsonType, `{"code":"rest_no_route"}`), want: SourceReaderMissing},
		"not WordPress":       {refuse: answer(200, "text/html", `<html>Welcome</html>`), want: SourceInvalid},
		"key not configured":  {refuse: answer(401, jsonType, `{"code":"invalid_signature"}`), want: SourcePairingRejected},
		"source database":     {refuse: answer(503, jsonType, `{"code":"source_unavailable"}`), want: SourceUnavailable},
		"page without fields": {refuse: answer(200, jsonType, `{"items":[]}`), want: SourceInvalid},
		"ids out of order":    {refuse: answer(200, jsonType, `{"items":[{"id":"0"}],"cursor":0,"done":true}`), want: SourceInvalid},
		"cursor not the last": {refuse: answer(200, jsonType, `{"items":[{"id":"4"}],"cursor":9,"done":true}`), want: SourceInvalid},
		"endless empty page":  {refuse: answer(200, jsonType, `{"items":[],"cursor":0,"done":false}`), want: SourceInvalid},
		"more than asked":     {refuse: answer(200, jsonType, `{"items":[{"id":1},{"id":2}],"cursor":2,"done":false}`), want: SourceInvalid},
	} {
		url := c.url
		if url == "" {
			url = m.site.URL
		}
		m.site.Refuse(c.refuse)
		base, err := sourceBase(url, true)
		if err == nil {
			reader := sourceReader{base: base, http: m.service.deps.SourceHTTP, woo: wooKeys{base, "ck_test", "cs_test"}}
			_, _, err = reader.wooList(ctx, "wc/v3/orders", map[string][]string{}, 1, 1)
		}
		if got := sourceClass(err); got != c.want {
			t.Errorf("%s: %q (%v), want %q", name, got, err, c.want)
		}
	}
	m.site.Refuse(nil)
	// A private address is a source only in development.
	public := *m.service
	public.deps.PrivateSources = false
	if _, err := public.ConnectSource(ctx, m.actor, session.ID, session.Revision, m.site.URL); sourceClass(err) != SourceURLInvalid {
		t.Fatalf("private source outside development: %v", err)
	}
	// Every refusal left the session as it was, so the same command can be retried.
	if now := m.must(m.service.CurrentSession(ctx, m.actor.StoreID)); now.Revision != session.Revision || now.State != SessionPairing {
		t.Fatalf("a failed connect changed the session: %+v", now)
	}
	if _, err := m.service.StartPreview(ctx, m.actor, session.ID, session.Revision); !errors.Is(err, ErrSessionNotConnected) {
		t.Fatalf("preview without a source: %v", err)
	}
	session = m.authorize(session)
	if session.State != SessionConnected || session.SourceURL != m.site.URL {
		t.Fatalf("connected: %+v", session)
	}

	// A source that fails mid-job leaves the job failed at its last good cursor; it resumes there.
	session = m.must(m.service.StartPreview(ctx, m.actor, session.ID, session.Revision))
	if _, err := m.service.AdvanceJob(ctx, m.actor, session.ID, session.Job.ID, session.Revision-1); !errors.Is(err, ErrSessionConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	session = m.must(m.service.AdvanceJob(ctx, m.actor, session.ID, session.Job.ID, session.Revision))
	if session.Job.State != JobRunning {
		t.Fatalf("the sample should need a second advance: %+v", session.Job)
	}
	m.site.Refuse(func(http.ResponseWriter, *http.Request) { time.Sleep(time.Second) })
	session = m.must(m.service.AdvanceJob(ctx, m.actor, session.ID, session.Job.ID, session.Revision))
	if session.Job.State != JobFailed || session.Job.ErrorClass != SourceTimeout || session.Job.FinishedAt != nil {
		t.Fatalf("timed-out job: %+v", session.Job)
	}
	if _, err := m.service.AdvanceJob(ctx, m.actor, session.ID, session.Job.ID, session.Revision); !errors.Is(err, ErrJobState) {
		t.Fatalf("advancing a failed job: %v", err)
	}
	m.site.Refuse(nil)
	session = m.must(m.service.CommandJob(ctx, m.actor, session.ID, session.Job.ID, session.Revision, "resume"))
	for range 10 {
		if session.Job.State != JobRunning {
			break
		}
		session = m.must(m.service.AdvanceJob(ctx, m.actor, session.ID, session.Job.ID, session.Revision))
	}
	if session.Job.State != JobCompleted || session.Job.ErrorClass != "" {
		t.Fatalf("resumed job: %+v", session.Job)
	}
	for _, r := range session.Job.Resources {
		want := sourcetest.Totals[r.Resource]
		if r.Resource == "customers" {
			want += 150
		}
		if r.Count != want || r.State != ResourceCompleted {
			t.Errorf("%s: %d records %s after the resume, want %d", r.Resource, r.Count, r.State, want)
		}
	}

	// A stop that lands while a page is being read wins: the page is discarded.
	session = m.must(m.service.StartPreview(ctx, m.actor, session.ID, session.Revision))
	stopped := make(chan Session, 1)
	m.site.Refuse(func(w http.ResponseWriter, _ *http.Request) {
		s, err := m.service.CommandJob(context.WithoutCancel(ctx), m.actor, session.ID, session.Job.ID, session.Revision, "stop")
		if err != nil {
			t.Error(err)
		}
		stopped <- s
		m.site.Refuse(nil)
		w.WriteHeader(503)
	})
	if _, err := m.service.AdvanceJob(ctx, m.actor, session.ID, session.Job.ID, session.Revision); !errors.Is(err, ErrSessionConflict) {
		t.Fatalf("advance against a concurrent stop: %v", err)
	}
	session = <-stopped
	if session.Job.State != JobStopped || session.Job.Resources[0].Count != 0 {
		t.Fatalf("stopped job: %+v", session.Job)
	}
	if _, err := m.service.StartPreview(ctx, m.actor, session.ID, session.Revision); err != nil {
		t.Fatalf("a stopped job can be replaced: %v", err)
	}
	if _, err := m.service.AdvanceJob(ctx, m.actor, uuid.New(), session.Job.ID, session.Revision); !errors.Is(err, ErrSessionMissing) {
		t.Fatalf("another session's ID: %v", err)
	}
}

func TestWooAdminOrigin(t *testing.T) {
	m := newMigration(t, 0)
	m.service.deps.AdminOrigin = "http://127.0.0.1:8787"
	ctx := t.Context()
	s := m.must(m.service.OpenSession(ctx, m.actor))
	_, err := m.service.ConnectSource(ctx, m.actor, s.ID, s.Revision, m.site.URL)
	if !errors.Is(err, ErrAdminHTTPSRequired) {
		t.Fatal("invalid Admin origin blamed on the source")
	}
	if m.must(m.service.CurrentSession(ctx, m.actor.StoreID)).Revision != s.Revision || len(m.site.Requests()) != 0 {
		t.Fatal("started pairing")
	}
}

func TestWooPreviewDeadline(t *testing.T) {
	m := newMigration(t, 0)
	s := m.connected()
	s = m.must(m.service.StartPreview(t.Context(), m.actor, s.ID, s.Revision))
	var maps int
	m.service.deps.SourceHTTP = &http.Client{Transport: shopTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, ".xml") {
			maps++
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	s = m.must(m.service.AdvanceJob(ctx, m.actor, s.ID, s.Job.ID, s.Revision))
	if ctx.Err() != nil || s.Job.State != JobRunning || maps != 1 {
		t.Fatalf("late checkpoint: %v %s %d", ctx.Err(), s.Job.State, maps)
	}
	s = m.must(m.service.AdvanceJob(t.Context(), m.actor, s.ID, s.Job.ID, s.Revision))
	if maps != 1 || s.Job.Resources[0].State != ResourceCompleted {
		t.Fatal("sitemap repeated or progress lost")
	}
}

func TestWooStalledPageStopsAfterCheckpoint(t *testing.T) {
	m := newMigration(t, 0)
	s := m.connected()
	s = m.must(m.service.StartPreview(t.Context(), m.actor, s.ID, s.Revision))
	m.service.deps.SourceHTTP = &http.Client{Transport: shopTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, ".xml") {
			return http.DefaultTransport.RoundTrip(r)
		}
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	for _, want := range []string{JobRunning, JobFailed} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		s = m.must(m.service.AdvanceJob(ctx, m.actor, s.ID, s.Job.ID, s.Revision))
		cancel()
		if s.Job.State != want {
			t.Fatalf("got %s, want %s", s.Job.State, want)
		}
	}
	if s.Job.ErrorClass != SourceTimeout {
		t.Fatal(s.Job.ErrorClass)
	}
}
