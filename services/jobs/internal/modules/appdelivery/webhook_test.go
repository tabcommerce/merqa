package appdelivery

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/publichttp"
	"tabcommerce.io/platform/sealedbox"
)

// tolerance is how far a receiver lets a signature's timestamp be from its clock (application-events.md
// "Signature").
const tolerance = 5 * time.Minute

// verified checks a signature header as a receiver does: the timestamp within tolerance of its clock,
// and the HMAC over "<t>.<body>" with the webhook's secret.
func verified(secret string, now time.Time, body []byte, header string) bool {
	var stamp, sum string
	for _, part := range strings.Split(header, ",") {
		if v, ok := strings.CutPrefix(part, "t="); ok {
			stamp = v
		} else if v, ok := strings.CutPrefix(part, "v1="); ok {
			sum = v
		}
	}
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil || sum == "" {
		return false
	}
	if d := now.Sub(time.Unix(seconds, 0)); d > tolerance || d < -tolerance {
		return false
	}
	return hmac.Equal([]byte(Signature(secret, time.Unix(seconds, 0), body)), []byte(header))
}

// sealedDestination seals a webhook's destination as the API does.
func sealedDestination(t *testing.T, key *sealedbox.PrivateKey, webhook uuid.UUID, url, secret string) []byte {
	t.Helper()
	plain, err := json.Marshal(destination{Webhook: webhook, URL: url, Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := key.Public().Seal(plain)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

// hooks is a store with one integration, a clock and an endpoint that records what it receives and
// answers with the next of its statuses (the last one from then on).
type hooks struct {
	t           *testing.T
	db          *pgxpool.Pool
	key         *sealedbox.PrivateKey
	store       uuid.UUID
	owner       uuid.UUID
	integration uuid.UUID
	clock       time.Time
	endpoint    *httptest.Server

	mu       sync.Mutex
	hits     []hit
	statuses []int
}

func newHooks(t *testing.T, statuses ...int) *hooks {
	t.Helper()
	ctx := context.Background()
	w := &hooks{t: t, db: pgtest.IsolatedPool(t), owner: uuid.New(), integration: uuid.New(), clock: time.Now().UTC().Truncate(time.Second), statuses: statuses}
	w.store = pgtest.Store(t, w.db)
	w.key, _ = sealedbox.GenerateKey()
	if _, err := w.db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Owner','x')`, w.owner, w.owner.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(ctx, `INSERT INTO integration_tokens(id,user_id,name,scopes,token_hash,created_at,expires_at,quota_window) VALUES ($1::uuid, $2, 'ERP', '{orders.read,products.read}', sha256($1::uuid::text::bytea), $3::timestamptz, $3::timestamptz+interval '30 days', $3::timestamptz)`, w.integration, w.owner, w.clock); err != nil {
		t.Fatal(err)
	}
	w.endpoint = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.mu.Lock()
		w.hits = append(w.hits, hit{r.Header.Clone(), body})
		status := http.StatusNoContent
		if len(w.statuses) > 0 {
			status = w.statuses[0]
			if len(w.statuses) > 1 {
				w.statuses = w.statuses[1:]
			}
		}
		w.mu.Unlock()
		rw.WriteHeader(status)
	}))
	t.Cleanup(w.endpoint.Close)
	return w
}

// webhook adds an active webhook of the integration, sending to url with the secret.
func (w *hooks) webhook(url, secret string, topics ...string) uuid.UUID {
	w.t.Helper()
	id := uuid.New()
	if _, err := w.db.Exec(context.Background(), `INSERT INTO application_installations(id,creator_id,token_id,name,topics,desired_state,revision,config,created_at,updated_at) VALUES ($1, $2, $3, 'ERP', $4, 'active', 1, $5, $6, $6)`, id, w.owner, w.integration, topics, sealedDestination(w.t, w.key, id, url, secret), w.clock); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *hooks) service(client *http.Client, loopback bool) *Service {
	if client == nil {
		client = w.endpoint.Client()
	}
	return &Service{DB: w.db, Sealing: w.key, HTTP: client, AllowLoopback: loopback, Now: func() time.Time { return w.clock }}
}

// emit consumes a platform event of the topic about order 41, as the bus hands it over.
func (w *hooks) emit(s *Service, id uuid.UUID, topic string) {
	w.t.Helper()
	raw, _ := json.Marshal(map[string]any{"id": id, "store_id": w.store, "version": 1, "type": topic, "time": w.clock.Format(time.RFC3339), "resource": map[string]string{"kind": "order", "id": "41"}, "origin": "platform"})
	if err := s.Consume(context.Background(), raw); err != nil {
		w.t.Fatal(err)
	}
}

func (w *hooks) deliver(s *Service) {
	w.t.Helper()
	if err := s.Deliver(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *hooks) received() []hit {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]hit(nil), w.hits...)
}

// record is a webhook's delivery record of an event.
type record struct {
	id               uuid.UUID
	state, reason    string
	attempts, status int
	next             time.Time
}

// records are the delivery records of the event for the webhook.
func (w *hooks) records(webhook, event uuid.UUID) []record {
	w.t.Helper()
	rows, err := w.db.Query(context.Background(), `SELECT id,state,reason,attempts,COALESCE(last_status,0),next_attempt_at FROM app_event_deliveries WHERE application_id=$1 AND event_id=$2`, webhook, event)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []record
	for rows.Next() {
		var r record
		if err := rows.Scan(&r.id, &r.state, &r.reason, &r.attempts, &r.status, &r.next); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// A delivery is signed with the webhook's sealed secret over the exact body, and every attempt of it
// carries the event's ID and the same delivery ID, so a receiver can deduplicate. The body holds
// identities only.
func TestWebhookDeliveryIsSignedAndCarriesAStableEventID(t *testing.T) {
	w := newHooks(t, http.StatusServiceUnavailable, http.StatusNoContent)
	secret := "erp_signing_secret_0123456789abcdef"
	s := w.service(nil, true)
	subscribed := w.webhook(w.endpoint.URL+"/hooks", secret, "order.paid", "product.changed")
	other := w.webhook(w.endpoint.URL+"/other", secret, "order.refunded")
	event := uuid.New()
	// The bus may hand the same event over again: it is queued once.
	w.emit(s, event, "order.paid")
	w.emit(s, event, "order.paid")
	queued := w.records(subscribed, event)
	if len(queued) != 1 || queued[0].state != "pending" || len(w.records(other, event)) != 0 {
		t.Fatalf("queued: %+v, for a webhook without the topic: %+v", queued, w.records(other, event))
	}
	w.deliver(s)
	if r := w.records(subscribed, event); len(r) != 1 || r[0].state != "retry" || r[0].status != 503 || r[0].attempts != 1 {
		t.Fatalf("after a 503: %+v", r)
	}
	first := w.clock
	w.clock = w.clock.Add(RetryAfter[0])
	w.deliver(s)
	if r := w.records(subscribed, event); len(r) != 1 || r[0].state != "accepted" || r[0].status != 204 || r[0].attempts != 2 || r[0].id != queued[0].id {
		t.Fatalf("after the retry: %+v", r)
	}
	got := w.received()
	if len(got) != 2 {
		t.Fatalf("%d requests", len(got))
	}
	want := `{"id":"` + event.String() + `","version":1,"type":"order.paid","store_id":"` + w.store.String() + `","time":"` + first.Format(time.RFC3339) + `","resource":{"id":41}}`
	for i, at := range []time.Time{first, w.clock} {
		h := got[i]
		if string(h.body) != want {
			t.Errorf("attempt %d body %s, want %s", i+1, h.body, want)
		}
		if h.header.Get(HeaderEvent) != event.String() || h.header.Get(HeaderDelivery) != queued[0].id.String() || h.header.Get(HeaderTopic) != "order.paid" || h.header.Get("Content-Type") != "application/json" {
			t.Errorf("attempt %d headers %v", i+1, h.header)
		}
		signature := h.header.Get(HeaderSignature)
		if !strings.HasPrefix(signature, "t="+strconv.FormatInt(at.Unix(), 10)+",v1=") || !verified(secret, at, h.body, signature) {
			t.Errorf("attempt %d signature %q does not verify at %v", i+1, signature, at)
		}
		if verified("another_signing_secret_0123456789abcdef", at, h.body, signature) || verified(secret, at, append([]byte(" "), h.body...), signature) || verified(secret, at.Add(tolerance+time.Second), h.body, signature) {
			t.Errorf("attempt %d signature %q verifies for another secret, body or time", i+1, signature)
		}
	}
	// The secret itself never travels.
	for _, h := range got {
		for name, values := range h.header {
			if strings.Contains(strings.Join(values, " "), secret) {
				t.Errorf("header %s carries the signing secret", name)
			}
		}
	}
}

// A delivery that keeps failing waits longer before each attempt (1 min, 5 min, 30 min, 2 h, 6 h) and
// is failed after the sixth; nothing is sent early, afterwards, or for the same event handed over again,
// and there is one record throughout.
func TestFailedDeliveryBacksOffThenFails(t *testing.T) {
	w := newHooks(t, http.StatusInternalServerError)
	s := w.service(nil, true)
	webhook := w.webhook(w.endpoint.URL+"/hooks", "erp_signing_secret_0123456789abcdef", "order.created")
	event := uuid.New()
	w.emit(s, event, "order.created")
	for attempt := 1; attempt <= MaxAttempts; attempt++ {
		w.deliver(s)
		r := w.records(webhook, event)
		if len(r) != 1 || len(w.received()) != attempt || r[0].attempts != attempt || r[0].status != 500 {
			t.Fatalf("attempt %d: %+v, %d requests", attempt, r, len(w.received()))
		}
		if attempt == MaxAttempts {
			if r[0].state != "failed" || r[0].reason != "attempt_limit" {
				t.Fatalf("after the last attempt: %+v", r[0])
			}
			break
		}
		wait := RetryAfter[attempt-1]
		if r[0].state != "retry" || r[0].reason != "endpoint_unavailable" || !r[0].next.Equal(w.clock.Add(wait)) {
			t.Fatalf("attempt %d: %+v, want a retry in %v", attempt, r[0], wait)
		}
		// Not before its time.
		w.clock = w.clock.Add(wait - time.Second)
		w.deliver(s)
		if len(w.received()) != attempt {
			t.Fatalf("attempt %d was followed by a send before its backoff", attempt)
		}
		w.clock = w.clock.Add(time.Second)
	}
	if len(RetryAfter) != MaxAttempts-1 {
		t.Fatalf("%d waits for %d attempts", len(RetryAfter), MaxAttempts)
	}
	for i := 1; i < len(RetryAfter); i++ {
		if RetryAfter[i] <= RetryAfter[i-1] {
			t.Fatalf("the wait after attempt %d does not grow", i+1)
		}
	}
	// Failed is final for the platform: no further send, and the event handed over again adds no record.
	w.clock = w.clock.Add(Window)
	w.emit(s, event, "order.created")
	w.deliver(s)
	if r := w.records(webhook, event); len(r) != 1 || r[0].state != "failed" || len(w.received()) != MaxAttempts {
		t.Fatalf("after the failure: %+v, %d requests", r, len(w.received()))
	}
}

// A delivery goes to public HTTPS only. A destination that is not, or whose name resolves to a private,
// loopback or link-local address, is refused without a connection, with the production client; the
// delivery fails at once and is not retried.
func TestWebhookTargetsOnPrivateNetworksAreRefused(t *testing.T) {
	w := newHooks(t)
	s := w.service(publichttp.New(false), false)
	secret := "erp_signing_secret_0123456789abcdef"
	targets := map[string]string{
		"a local listener":    w.endpoint.URL + "/hooks",
		"plain HTTP":          "http://hooks.example/merqa",
		"a private address":   "https://10.0.0.5/hooks",
		"a private range":     "https://192.168.1.10/hooks",
		"loopback":            "https://127.0.0.1/hooks",
		"IPv6 loopback":       "https://[::1]/hooks",
		"cloud metadata":      "https://169.254.169.254/latest/meta-data/",
		"carrier-grade NAT":   "https://100.64.0.1/hooks",
		"an IPv4-mapped host": "https://[::ffff:10.0.0.5]/hooks",
		"a platform address":  "https://168.63.129.16/hooks",
		"IPv6 metadata":       "https://[fd00:ec2::254]/latest/meta-data/",
		"IPv6 link-local":     "https://[fe80::1]/hooks",
		"a NAT64 address":     "https://[64:ff9b::a00:5]/hooks",
		"a 6to4 address":      "https://[2002:a00:5::1]/hooks",
		"the unspecified":     "https://0.0.0.0/hooks",
		"userinfo":            "https://hooks.example@10.0.0.5/hooks",
		"another port":        "https://hooks.example:8443/merqa",
		"a name for loopback": "https://localhost/hooks",
	}
	event := uuid.New()
	webhooks := map[string]uuid.UUID{}
	for name, url := range targets {
		webhooks[name] = w.webhook(url, secret, "order.paid")
		if name != "a name for loopback" && Allowed(url, false) {
			t.Errorf("%s (%s) is allowed", name, url)
		}
	}
	w.emit(s, event, "order.paid")
	w.deliver(s)
	for name, id := range webhooks {
		if r := w.records(id, event); len(r) != 1 || r[0].state != "failed" || r[0].reason != "destination_refused" || r[0].status != 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if got := w.received(); len(got) != 0 {
		t.Fatalf("%d requests reached a local listener", len(got))
	}
	// Refused is final: nothing is sent later either.
	w.clock = w.clock.Add(time.Hour)
	w.deliver(s)
	if got := w.received(); len(got) != 0 {
		t.Fatalf("%d requests reached a local listener on a later round", len(got))
	}
	// The name is judged by what it resolves to, at the moment of the connection.
	o := Send(context.Background(), publichttp.New(false), false, w.clock, Request{URL: "https://localhost/hooks", Secret: secret, Topic: "order.paid", Event: event, Delivery: uuid.New(), Body: []byte(`{}`)})
	if !o.Refused || o.Sent {
		t.Fatalf("a name that resolves to loopback: %+v", o)
	}
	if !Allowed("https://hooks.example/merqa", false) || !Allowed("https://hooks.example:443/merqa", false) {
		t.Fatal("a public HTTPS destination is refused")
	}
	// Loopback HTTP is a development convenience only.
	if Allowed("http://127.0.0.1:8080/hooks", false) || !Allowed("http://127.0.0.1:8080/hooks", true) || Allowed("http://10.0.0.5/hooks", true) {
		t.Fatal("loopback HTTP outside development, or a private address in it")
	}
}

// Only an active webhook is queued for; what was queued before a pause is not sent after it, and a
// resumed webhook receives what happens from then on.
func TestPausedWebhookReceivesNothingUntilResumed(t *testing.T) {
	w := newHooks(t)
	ctx := context.Background()
	s := w.service(nil, true)
	webhook := w.webhook(w.endpoint.URL+"/hooks", "erp_signing_secret_0123456789abcdef", "order.paid")
	before, during, after := uuid.New(), uuid.New(), uuid.New()
	w.emit(s, before, "order.paid")
	// The owner pauses (the API raises the revision); the queued delivery is still there, as when the
	// pause and a claim race.
	if _, err := w.db.Exec(ctx, `UPDATE application_installations SET desired_state='paused',revision=2 WHERE id=$1`, webhook); err != nil {
		t.Fatal(err)
	}
	w.emit(s, during, "order.paid")
	w.deliver(s)
	if r := w.records(webhook, before); len(r) != 1 || r[0].state != "cancelled" || r[0].reason != "grant_changed" {
		t.Fatalf("queued before the pause: %+v", r)
	}
	if r := w.records(webhook, during); len(r) != 0 {
		t.Fatalf("queued while paused: %+v", r)
	}
	if _, err := w.db.Exec(ctx, `UPDATE application_installations SET desired_state='active',revision=3 WHERE id=$1`, webhook); err != nil {
		t.Fatal(err)
	}
	w.emit(s, after, "order.paid")
	w.deliver(s)
	if r := w.records(webhook, after); len(r) != 1 || r[0].state != "accepted" {
		t.Fatalf("after resuming: %+v", r)
	}
	got := w.received()
	if len(got) != 1 || got[0].header.Get(HeaderEvent) != after.String() {
		t.Fatalf("requests: %d", len(got))
	}
	// A removed webhook has no destination left: nothing is queued and nothing sent.
	if _, err := w.db.Exec(ctx, `UPDATE application_installations SET desired_state='removed',config=NULL,revision=4 WHERE id=$1`, webhook); err != nil {
		t.Fatal(err)
	}
	removed := uuid.New()
	w.emit(s, removed, "order.paid")
	w.deliver(s)
	if r := w.records(webhook, removed); len(r) != 0 || len(w.received()) != 1 {
		t.Fatalf("after removal: %+v, %d requests", r, len(w.received()))
	}
}

func TestAppWebhookSurvivesCredentialRevocation(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	w := newHooks(t, 503, 204)
	if _, err := w.db.Exec(t.Context(), `WITH token AS (UPDATE integration_tokens SET kind='app',user_id=NULL,revoked_at=now() WHERE id=$1 RETURNING id,scopes)
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,scopes,token_id,credential_state)
 SELECT $2,'app',$3,sha256($3),scopes,id,'reauthorization_required' FROM token`, w.integration, w.endpoint.URL+"/app", w.localSnapshot()); err != nil {
		t.Fatal(err)
	}
	secret := "erp_signing_secret_0123456789abcdef"
	s := w.service(nil, true)
	id := w.webhook(w.endpoint.URL, secret, "order.paid")
	event := uuid.New()
	w.emit(s, event, "order.paid")
	w.deliver(s)
	w.clock = w.clock.Add(RetryAfter[0])
	w.deliver(s)
	records := w.records(id, event)
	hits := w.received()
	if len(records) != 1 || records[0].state != "accepted" || records[0].attempts != 2 || len(hits) != 2 || !verified(secret, w.clock, hits[1].body, hits[1].header.Get("X-Merqa-Signature")) {
		t.Fatal("delivery did not survive revocation")
	}
}

func (w *hooks) localSnapshot() []byte {
	return []byte(`{"client_id":"` + w.endpoint.URL + `/app","merqa":{"webhook_hosts":["` + strings.TrimPrefix(w.endpoint.URL, "http://") + `"]}}`)
}

func TestDeliveryRechecksAppLoopbackPermission(t *testing.T) {
	for _, test := range []string{"public client", "unregistered port", "other host", "wrong snapshot", "test", "production", "development ", "disabled"} {
		t.Run(test, func(t *testing.T) {
			w, id, event := noticeFixture(t, true, 204)
			t.Setenv("APP_ENV", "development")
			client := w.endpoint.URL + "/app"
			snapshot := string(w.localSnapshot())
			switch test {
			case "public client":
				client = "https://erp.example/app"
				snapshot = strings.Replace(snapshot, w.endpoint.URL+"/app", client, 1)
			case "wrong snapshot":
				client = "http://localhost/app"
			case "unregistered port":
				snapshot = strings.Replace(snapshot, strings.TrimPrefix(w.endpoint.URL, "http://")+`"]`, `127.0.0.1"]`, 1)
			case "other host":
				snapshot = strings.Replace(snapshot, `["127.0.0.1`, `["localhost`, 1)
			case "disabled":
			default:
				t.Setenv("APP_ENV", test)
			}
			if _, err := w.db.Exec(t.Context(), `UPDATE external_apps SET client_id=$1,metadata=$2`, client, []byte(snapshot)); err != nil {
				t.Fatal(err)
			}
			w.deliver(w.service(nil, test != "disabled"))
			if len(w.received()) != 0 {
				t.Fatal("refused callback reached local server")
			}
			assertNoticeDone(t, w, id, event, "failed")
		})
	}
}
