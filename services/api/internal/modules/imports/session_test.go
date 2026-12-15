package imports

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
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
	m.service = New(Deps{DB: db, Sealing: sealing, SourceHTTP: &http.Client{Timeout: 400 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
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
	m.site.Pair(s.PublicKey)
	return m.must(m.service.ConnectSource(m.t.Context(), m.actor, s.ID, s.Revision, m.site.URL))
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
	_, _, sealed, _, _ := m.row()
	seed, err := m.sealing.Open(sealed)
	if err != nil || len(seed) != ed25519.SeedSize {
		t.Fatalf("the stored key does not open with the sealing key: %v", err)
	}
	if public := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey); base64.StdEncoding.EncodeToString(public) != opened.PublicKey {
		t.Fatal("the session shows a different public key than the sealed pair")
	}
	if bytes.Contains(sealed, seed) {
		t.Fatal("the key is stored in the clear")
	}
	// Neither the session nor a refusal carries the private half.
	m.site.Pair(opened.PublicKey)
	connected := m.must(m.service.ConnectSource(ctx, m.actor, opened.ID, opened.Revision, m.site.URL))
	m.site.Pair("")
	_, refused := m.service.ConnectSource(ctx, m.actor, connected.ID, connected.Revision, m.site.URL)
	if sourceClass(refused) != SourcePairingRejected {
		t.Fatalf("unpaired site: %v", refused)
	}
	shown, _ := json.Marshal(connected)
	for _, secret := range []string{base64.StdEncoding.EncodeToString(seed), base64.StdEncoding.EncodeToString(sealed)} {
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
	m.site.Pair(m.must(m.service.OpenSession(ctx, m.actor)).PublicKey)
	idle := m.must(m.service.CurrentSession(ctx, m.actor.StoreID))
	idle = m.must(m.service.ConnectSource(ctx, m.actor, idle.ID, idle.Revision, m.site.URL))
	m.clock = m.clock.Add(sessionIdle + time.Hour)
	expired := m.must(m.service.CurrentSession(ctx, m.actor.StoreID))
	state, url, sealed, job, _ := m.row()
	if expired.State != SessionExpired || expired.PublicKey != "" || expired.SourceURL != "" || state != SessionExpired || url != "" || sealed != nil || string(job) != "{}" {
		t.Fatalf("expired session keeps its pairing: %+v %q %q %v %s", expired, state, url, sealed, job)
	}
	if _, err := m.service.StartPreview(ctx, m.actor, idle.ID, idle.Revision); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("command on an expired session: %v", err)
	}
	if again := m.must(m.service.OpenSession(ctx, m.actor)); again.State != SessionPairing || again.ID == idle.ID || again.PublicKey == idle.PublicKey {
		t.Fatalf("an expired session is not replaced by a fresh pairing: %+v", again)
	}
	var events int
	if err := m.db.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE resource_type='import_session'").Scan(&events); err != nil || events != 6 {
		t.Fatalf("audit events: %d %v", events, err)
	}
}

func TestUnreachableUnsupportedAndExpiredSourcesFailClearly(t *testing.T) {
	m := newMigration(t, 150)
	ctx := t.Context()
	session := m.must(m.service.OpenSession(ctx, m.actor))
	m.site.Pair(session.PublicKey)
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
		"not WordPress":       {refuse: answer(200, "text/html", `<html>Welcome</html>`), want: SourceReaderMissing},
		"key not configured":  {refuse: answer(401, jsonType, `{"code":"invalid_signature"}`), want: SourcePairingRejected},
		"guard not set up":    {refuse: answer(503, jsonType, `{"code":"guard_unavailable"}`), want: SourceGuardUnavailable},
		"source database":     {refuse: answer(503, jsonType, `{"code":"source_unavailable"}`), want: SourceUnavailable},
		"unsupported reader":  {refuse: answer(422, jsonType, `{"code":"invalid_page"}`), want: SourceUnsupported},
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
		_, err := m.service.ConnectSource(ctx, m.actor, session.ID, session.Revision, url)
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
	session = m.must(m.service.ConnectSource(ctx, m.actor, session.ID, session.Revision, m.site.URL+"/"))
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
