package integrations

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

const hookSecret = "test_webhook_signing_secret_1234567890"

// opened is a webhook's sealed destination, opened as Jobs opens it to send.
func opened(t *testing.T, s *Service, sealed []byte) destination {
	t.Helper()
	plain, e := s.deps.Sealing.Open(sealed)
	if e != nil {
		t.Fatal(e)
	}
	var d destination
	if e = json.Unmarshal(plain, &d); e != nil {
		t.Fatal(e)
	}
	return d
}

// integrationWith makes an integration with the scopes.
func integrationWith(t *testing.T, s *Service, user, store uuid.UUID, now time.Time, scopes ...string) Created {
	t.Helper()
	made, e := s.Create(context.Background(), user, store, CreateRequest{ID: uuid.New(), Name: "ERP", Scopes: scopes, ExpiresAt: now.Add(48 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	return made
}

func activeHook(topics ...string) WebhookCommand {
	return WebhookCommand{Name: "ERP", State: "active", Topics: topics, CallbackURL: "https://erp.example/hooks", SigningSecret: hookSecret}
}

// queuedState is a delivery's state and reason.
func queuedState(t *testing.T, s *Service, id uuid.UUID) (state, reason string) {
	t.Helper()
	if e := s.deps.DB.QueryRow(context.Background(), `SELECT state,reason FROM app_event_deliveries WHERE id=$1`, id).Scan(&state, &reason); e != nil {
		t.Fatal(e)
	}
	return
}

// queue adds a store-topic delivery for the webhook as the Jobs consumer does, at a revision, in a state.
func queue(t *testing.T, s *Service, store, hook uuid.UUID, revision int64, state string, created time.Time) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if e := s.deps.DB.QueryRow(context.Background(), `INSERT INTO app_event_deliveries(event_id,application_id,revision,topic,body,state,attempts,total_attempts,next_attempt_at,deadline_at,created_at,finished_at)
VALUES(gen_random_uuid(),$1,$2,'product.changed','{"id":"x"}',$3::text,CASE WHEN $3::text='pending' THEN 0 ELSE 6 END,CASE WHEN $3::text='pending' THEN 0 ELSE 6 END,$4::timestamptz,$4::timestamptz+interval '24 hours',$4::timestamptz,CASE WHEN $3::text IN ('pending','retry','sending') THEN NULL ELSE $4::timestamptz END) RETURNING id`, hook, revision, state, created).Scan(&id); e != nil {
		t.Fatal(e)
	}
	return id
}

// A webhook is paused, resumed and removed on its own: none of it touches the integration's key, and a
// removed webhook does not come back.
func TestWebhookPauseAndResumeLeaveTheKeyAlone(t *testing.T) {
	s, _, user, store, now := fixture(t)
	ctx := context.Background()
	parent := integrationWith(t, s, user, store, *now, "products.read")
	admitted := func(step string) {
		t.Helper()
		a, e := s.Begin(ctx, parent.Token, "products.read", "listProducts", uuid.New())
		if e != nil {
			t.Fatalf("the key after %s: %v", step, e)
		}
		s.Finish(ctx, a, 200)
	}
	id := uuid.New()
	hook, e := s.CommandWebhook(ctx, user, store, parent.Credential.ID, id, activeHook("product.changed"))
	if e != nil || hook.Status != "active" || hook.Revision != 1 || hook.IntegrationID != parent.Credential.ID {
		t.Fatalf("create %+v %v", hook, e)
	}
	admitted("create")
	if hook, e = s.SetWebhookState(ctx, user, store, parent.Credential.ID, id, 1, "paused"); e != nil || hook.Status != "paused" || hook.Revision != 2 {
		t.Fatalf("pause %+v %v", hook, e)
	}
	admitted("pause")
	if hook, e = s.SetWebhookState(ctx, user, store, parent.Credential.ID, id, 2, "active"); e != nil || hook.Status != "active" || hook.Revision != 3 {
		t.Fatalf("resume %+v %v", hook, e)
	}
	listed, e := s.Integration(ctx, user, store, parent.Credential.ID)
	if e != nil || len(listed.Webhooks) != 1 || listed.Webhooks[0].ID != id || listed.Webhooks[0].Status != "active" {
		t.Fatalf("the integration's webhooks: %+v %v", listed.Webhooks, e)
	}
	if hook, e = s.SetWebhookState(ctx, user, store, parent.Credential.ID, id, 3, "removed"); e != nil || hook.Status != "removed" {
		t.Fatalf("remove %+v %v", hook, e)
	}
	admitted("removal")
	if got, e := s.Get(ctx, user, store, parent.Credential.ID); e != nil || got.RevokedAt != nil || got.Revision != 1 {
		t.Fatalf("removing a webhook changed its integration: %+v %v", got, e)
	}
	if listed, e = s.Integration(ctx, user, store, parent.Credential.ID); e != nil || len(listed.Webhooks) != 0 {
		t.Fatalf("a removed webhook is still listed: %+v %v", listed.Webhooks, e)
	}
	in := activeHook("product.changed")
	in.ExpectedRevision = 4
	if _, e = s.CommandWebhook(ctx, user, store, parent.Credential.ID, id, in); !errors.Is(e, ErrWebhookConflict) {
		t.Fatalf("a removed webhook came back: %v", e)
	}
}

// A webhook belongs to one integration of its store, whose scopes cover its topics in any state; an
// integration may have several.
func TestWebhookBelongsToItsIntegration(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	parent := integrationWith(t, s, user, store, *now, "products.read")
	other := integrationWith(t, s, user, store, *now, "products.read")
	id := uuid.New()
	if _, e := s.CommandWebhook(ctx, uuid.New(), store, parent.Credential.ID, id, activeHook("product.changed")); !errors.Is(e, ErrForbidden) {
		t.Fatalf("non-owner %v", e)
	}
	peer, _, peerUser, foreignStore, _ := fixture(t)
	foreign := integrationWith(t, peer, peerUser, foreignStore, *now, "products.read")
	if _, e := s.CommandWebhook(ctx, user, store, foreign.Credential.ID, id, activeHook("product.changed")); !errors.Is(e, ErrNotFound) {
		t.Fatalf("another store's integration %v", e)
	}
	if _, e := s.CommandWebhook(ctx, user, store, uuid.New(), id, activeHook("product.changed")); !errors.Is(e, ErrNotFound) {
		t.Fatalf("unknown integration %v", e)
	}
	for _, state := range []string{"active", "paused"} {
		in := activeHook("inventory.changed", "product.changed")
		in.State = state
		if _, e := s.CommandWebhook(ctx, user, store, parent.Credential.ID, id, in); !errors.Is(e, ErrScope) {
			t.Fatalf("a %s webhook with a topic outside the integration's scopes: %v", state, e)
		}
	}
	for name, topics := range map[string][]string{"unknown": {"payment.captured"}, "app data": {"app_data.row_created"}, "platform": {"catalog.sync_required"}, "test": {"app.test"}, "twice": {"product.changed", "product.changed"}, "none": {}} {
		if _, e := s.CommandWebhook(ctx, user, store, parent.Credential.ID, id, activeHook(topics...)); !errors.Is(e, ErrInvalid) {
			t.Errorf("%s topic: %v", name, e)
		}
	}
	hook, e := s.CommandWebhook(ctx, user, store, parent.Credential.ID, id, activeHook("product.changed"))
	if e != nil || hook.Status != "active" {
		t.Fatal(hook, e)
	}
	second, e := s.CommandWebhook(ctx, user, store, parent.Credential.ID, uuid.New(), activeHook("product.deleted"))
	if e != nil || second.IntegrationID != parent.Credential.ID {
		t.Fatalf("a second webhook of the same integration: %+v %v", second, e)
	}
	if all, e := s.Integrations(ctx, user, store); e != nil || len(all) != 2 || len(all[0].Webhooks)+len(all[1].Webhooks) != 2 {
		t.Fatalf("integrations with their webhooks: %+v %v", all, e)
	}
	// Under another integration's path the webhook does not exist.
	in := activeHook("product.changed")
	in.ExpectedRevision = 1
	if _, e = s.CommandWebhook(ctx, user, store, other.Credential.ID, id, in); !errors.Is(e, ErrWebhookNotFound) {
		t.Fatalf("command through another integration: %v", e)
	}
	if _, e = s.Webhook(ctx, user, store, other.Credential.ID, id); !errors.Is(e, ErrWebhookNotFound) {
		t.Fatalf("read through another integration: %v", e)
	}
	if _, e = s.WebhookDeliveries(ctx, user, store, other.Credential.ID, id, ""); !errors.Is(e, ErrWebhookNotFound) {
		t.Fatalf("deliveries through another integration: %v", e)
	}
	if _, e = s.WebhookDeliveryAction(ctx, user, store, other.Credential.ID, id, uuid.New(), "test"); !errors.Is(e, ErrWebhookNotFound) {
		t.Fatalf("test through another integration: %v", e)
	}
	if _, e = peer.Webhook(ctx, user, foreignStore, parent.Credential.ID, id); !errors.Is(e, ErrForbidden) {
		t.Fatalf("another store %v", e)
	}
	if _, e = s.WebhookDeliveries(ctx, uuid.New(), store, parent.Credential.ID, id, ""); !errors.Is(e, ErrForbidden) {
		t.Fatalf("non-owner deliveries %v", e)
	}
	if _, e = db.Exec(ctx, `UPDATE application_installations SET token_id=$1 WHERE id=$2`, foreign.Credential.ID, id); e == nil {
		t.Fatal("the database let a webhook name another store's integration")
	}
}

// Revoking an integration removes its webhooks: their sealed destinations are cleared, what they had
// queued is not sent, and it takes no new webhook. Another integration's webhooks are untouched.
func TestRevokingAnIntegrationRemovesItsWebhooks(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	parent := integrationWith(t, s, user, store, *now, "products.read")
	other := integrationWith(t, s, user, store, *now, "products.read")
	active, paused, kept := uuid.New(), uuid.New(), uuid.New()
	if _, e := s.CommandWebhook(ctx, user, store, parent.Credential.ID, active, activeHook("product.changed")); e != nil {
		t.Fatal(e)
	}
	in := activeHook("product.deleted")
	in.State = "paused"
	if _, e := s.CommandWebhook(ctx, user, store, parent.Credential.ID, paused, in); e != nil {
		t.Fatal(e)
	}
	if _, e := s.CommandWebhook(ctx, user, store, other.Credential.ID, kept, activeHook("product.changed")); e != nil {
		t.Fatal(e)
	}
	pending, retrying := queue(t, s, store, active, 1, "pending", *now), queue(t, s, store, active, 1, "retry", *now)
	sending, accepted := queue(t, s, store, active, 1, "sending", *now), queue(t, s, store, active, 1, "accepted", *now)
	untouched := queue(t, s, store, kept, 1, "pending", *now)
	if e := s.Revoke(ctx, user, store, parent.Credential.ID); e != nil {
		t.Fatal(e)
	}
	for _, id := range []uuid.UUID{active, paused} {
		var state string
		var sealed []byte
		var revision int64
		if e := db.QueryRow(ctx, `SELECT desired_state,config,revision FROM application_installations WHERE id=$1`, id).Scan(&state, &sealed, &revision); e != nil || state != "removed" || sealed != nil || revision != 2 {
			t.Errorf("a revoked integration's webhook: %s, %d sealed bytes, revision %d, %v", state, len(sealed), revision, e)
		}
	}
	for name, c := range map[string]struct {
		id            uuid.UUID
		state, reason string
	}{
		"queued": {pending, "cancelled", "grant_changed"}, "waiting for a retry": {retrying, "cancelled", "grant_changed"},
		"in flight": {sending, "sending", ""}, "accepted": {accepted, "accepted", ""}, "another integration's": {untouched, "pending", ""},
	} {
		if state, reason := queuedState(t, s, c.id); state != c.state || reason != c.reason {
			t.Errorf("%s: %s %s", name, state, reason)
		}
	}
	if hook, e := s.Webhook(ctx, user, store, other.Credential.ID, kept); e != nil || hook.Status != "active" || hook.Revision != 1 {
		t.Errorf("another integration's webhook: %+v %v", hook, e)
	}
	if _, e := s.CommandWebhook(ctx, user, store, parent.Credential.ID, uuid.New(), activeHook("product.changed")); !errors.Is(e, ErrConflict) {
		t.Errorf("a revoked integration took a webhook: %v", e)
	}
	// Nothing holds the revoked integration back from deletion.
	if e := s.Delete(ctx, user, store, parent.Credential.ID); e != nil {
		t.Errorf("deleting a revoked integration: %v", e)
	}
}

// A webhook's destination is stored sealed and never returned; unsafe URLs, half a destination and stale
// revisions are refused; removal clears it.
func TestWebhookDestinationIsValidatedAndSealed(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	parent := integrationWith(t, s, user, store, *now, "products.read").Credential.ID
	id := uuid.New()
	in := activeHook("product.changed")
	hook, e := s.CommandWebhook(ctx, user, store, parent, id, in)
	if e != nil || hook.Status != "active" || hook.Revision != 1 || hook.DesiredState != "active" {
		t.Fatalf("create %+v %v", hook, e)
	}
	sealed := func() (config []byte) {
		t.Helper()
		if e := db.QueryRow(ctx, `SELECT config FROM application_installations WHERE id=$1`, id).Scan(&config); e != nil {
			t.Fatal(e)
		}
		return
	}
	// Unsafe destinations and half a destination are refused; nothing changes.
	for name, c := range map[string]WebhookCommand{
		"plain http":                   {CallbackURL: "http://erp.example/hooks", SigningSecret: hookSecret},
		"private host":                 {CallbackURL: "https://10.0.0.8/hooks", SigningSecret: hookSecret},
		"loopback":                     {CallbackURL: "https://127.0.0.1/hooks", SigningSecret: hookSecret},
		"link-local":                   {CallbackURL: "https://169.254.169.254/latest/meta-data", SigningSecret: hookSecret},
		"IPv6 loopback":                {CallbackURL: "https://[::1]/hooks", SigningSecret: hookSecret},
		"another port":                 {CallbackURL: "https://erp.example:8443/hooks", SigningSecret: hookSecret},
		"the default port spelled out": {CallbackURL: "https://erp.example:443/hooks", SigningSecret: hookSecret},
		"an empty port":                {CallbackURL: "https://erp.example:/hooks", SigningSecret: hookSecret},
		"carrier-grade NAT":            {CallbackURL: "https://100.64.0.1/hooks", SigningSecret: hookSecret},
		"a platform address":           {CallbackURL: "https://168.63.129.16/hooks", SigningSecret: hookSecret},
		"an IPv4-mapped host":          {CallbackURL: "https://[::ffff:169.254.169.254]/hooks", SigningSecret: hookSecret},
		"IPv6 metadata":                {CallbackURL: "https://[fd00:ec2::254]/hooks", SigningSecret: hookSecret},
		"IPv6 link-local":              {CallbackURL: "https://[fe80::1]/hooks", SigningSecret: hookSecret},
		"a translated address":         {CallbackURL: "https://[64:ff9b::a00:8]/hooks", SigningSecret: hookSecret},
		"the unspecified address":      {CallbackURL: "https://0.0.0.0/hooks", SigningSecret: hookSecret},
		"a space":                      {CallbackURL: "https://erp.example/hooks x", SigningSecret: hookSecret},
		"a line break":                 {CallbackURL: "https://erp.example/hooks\n", SigningSecret: hookSecret},
		"no host":                      {CallbackURL: "https:///hooks", SigningSecret: hookSecret},
		"another scheme":               {CallbackURL: "gopher://erp.example/hooks", SigningSecret: hookSecret},
		"userinfo":                     {CallbackURL: "https://user:pw@erp.example/hooks", SigningSecret: hookSecret},
		"fragment":                     {CallbackURL: "https://erp.example/hooks#x", SigningSecret: hookSecret},
		"short secret":                 {CallbackURL: "https://erp.example/hooks", SigningSecret: "short"},
		"url only":                     {CallbackURL: "https://erp.example/hooks"},
		"secret only":                  {SigningSecret: hookSecret},
		"removed with a":               {CallbackURL: "https://erp.example/hooks", SigningSecret: hookSecret, State: "removed"},
	} {
		c.Name, c.Topics, c.ExpectedRevision = "ERP", in.Topics, 1
		if c.State == "" {
			c.State = "active"
		}
		if _, e := s.CommandWebhook(ctx, user, store, parent, id, c); !errors.Is(e, ErrInvalid) {
			t.Errorf("%s: %v", name, e)
		}
	}
	if _, e := s.CommandWebhook(ctx, user, store, parent, uuid.New(), WebhookCommand{Name: "No destination", State: "active", Topics: []string{"product.changed"}}); !errors.Is(e, ErrInvalid) {
		t.Errorf("active without a destination: %v", e)
	}
	if _, e := s.CommandWebhook(ctx, user, store, parent, id, in); !errors.Is(e, ErrWebhookConflict) {
		t.Errorf("stale revision: %v", e)
	}
	if d := opened(t, s, sealed()); d.URL != "https://erp.example/hooks" || d.Secret != hookSecret {
		t.Fatalf("a refused command changed the destination: %+v", d)
	}
	// A new destination replaces the sealed one; a webhook without one needs setup before it is active.
	in.ExpectedRevision, in.CallbackURL, in.SigningSecret = 1, "https://erp.example/v2", "rotated_webhook_signing_secret_123456"
	if hook, e = s.CommandWebhook(ctx, user, store, parent, id, in); e != nil || hook.Revision != 2 {
		t.Fatalf("new destination %+v %v", hook, e)
	}
	if d := opened(t, s, sealed()); d.Webhook != id || d.URL != "https://erp.example/v2" || d.Secret != "rotated_webhook_signing_secret_123456" {
		t.Fatalf("after the new destination: %+v", d)
	}
	later := uuid.New()
	if hook, e = s.CommandWebhook(ctx, user, store, parent, later, WebhookCommand{Name: "Later", State: "paused", Topics: []string{"product.changed"}}); e != nil || hook.Status != "setup_required" {
		t.Fatalf("paused without a destination %+v %v", hook, e)
	}
	if _, e = s.SetWebhookState(ctx, user, store, parent, later, 1, "active"); !errors.Is(e, ErrInvalid) {
		t.Fatalf("resumed without a destination: %v", e)
	}
	if _, e = s.WebhookDeliveryAction(ctx, user, store, parent, later, uuid.New(), "test"); !errors.Is(e, ErrWebhookConflict) {
		t.Fatalf("a test for a webhook that is not active: %v", e)
	}
	in.ExpectedRevision, in.State, in.CallbackURL, in.SigningSecret = 2, "removed", "", ""
	if hook, e = s.CommandWebhook(ctx, user, store, parent, id, in); e != nil || hook.Status != "removed" {
		t.Fatalf("remove %+v %v", hook, e)
	}
	if sealed() != nil {
		t.Fatal("a removed webhook keeps its destination")
	}
}

// Every command (new destination, pause, resume, removal) cancels the deliveries queued under the
// webhook's earlier revision; a send in flight and finished deliveries are left alone.
func TestWebhookCommandCancelsQueuedDeliveries(t *testing.T) {
	s, _, user, store, now := fixture(t)
	ctx := context.Background()
	parent := integrationWith(t, s, user, store, *now, "products.read").Credential.ID
	id, other := uuid.New(), uuid.New()
	in := activeHook("product.changed")
	if _, e := s.CommandWebhook(ctx, user, store, parent, id, in); e != nil {
		t.Fatal(e)
	}
	if _, e := s.CommandWebhook(ctx, user, store, parent, other, activeHook("product.changed")); e != nil {
		t.Fatal(e)
	}
	steps := []func(c *WebhookCommand){
		func(c *WebhookCommand) {
			c.CallbackURL, c.SigningSecret = "https://erp.example/v2", "rotated_webhook_signing_secret_123456"
		},
		func(c *WebhookCommand) { c.CallbackURL, c.SigningSecret, c.State = "", "", "paused" },
		func(c *WebhookCommand) { c.State = "active" },
		func(c *WebhookCommand) { c.State = "removed" },
	}
	for i, step := range steps {
		revision := int64(i + 1)
		pending, retrying := queue(t, s, store, id, revision, "pending", *now), queue(t, s, store, id, revision, "retry", *now)
		sending, accepted := queue(t, s, store, id, revision, "sending", *now), queue(t, s, store, id, revision, "accepted", *now)
		untouched := queue(t, s, store, other, 1, "pending", *now)
		in.ExpectedRevision = revision
		step(&in)
		if _, e := s.CommandWebhook(ctx, user, store, parent, id, in); e != nil {
			t.Fatalf("step %d: %v", i, e)
		}
		for name, c := range map[string]struct {
			id            uuid.UUID
			state, reason string
		}{
			"queued": {pending, "cancelled", "grant_changed"}, "waiting for a retry": {retrying, "cancelled", "grant_changed"},
			"in flight": {sending, "sending", ""}, "accepted": {accepted, "accepted", ""}, "another webhook's": {untouched, "pending", ""},
		} {
			if state, reason := queuedState(t, s, c.id); state != c.state || reason != c.reason {
				t.Errorf("step %d, %s: %s %s", i, name, state, reason)
			}
		}
	}
}

// An owner retry of a failed or expired delivery starts one new round with the same identity under the
// same grant within 30 days, without a second record; accepted, cancelled, older and other grants'
// deliveries cannot be replayed. A test notification queues once per event ID.
func TestWebhookOwnerRetryStartsOneRound(t *testing.T) {
	s, _, user, store, now := fixture(t)
	ctx := context.Background()
	parent := integrationWith(t, s, user, store, *now, "products.read").Credential.ID
	id := uuid.New()
	in := activeHook("product.changed")
	if _, e := s.CommandWebhook(ctx, user, store, parent, id, in); e != nil {
		t.Fatal(e)
	}
	failed, expired := queue(t, s, store, id, 1, "failed", now.Add(-time.Hour)), queue(t, s, store, id, 1, "expired", now.Add(-29*24*time.Hour))
	for _, delivery := range []uuid.UUID{failed, expired} {
		var before uuid.UUID
		_ = s.deps.DB.QueryRow(ctx, `SELECT event_id FROM app_event_deliveries WHERE id=$1`, delivery).Scan(&before)
		page, e := s.WebhookDeliveryAction(ctx, user, store, parent, id, delivery, "retry")
		if e != nil || len(page.Items) != 2 {
			t.Fatalf("retry: %d records, %v", len(page.Items), e)
		}
		var state, reason string
		var attempts, round int
		var deadline time.Time
		var event uuid.UUID
		if e := s.deps.DB.QueryRow(ctx, `SELECT state,reason,attempts,round,deadline_at,event_id FROM app_event_deliveries WHERE id=$1`, delivery).Scan(&state, &reason, &attempts, &round, &deadline, &event); e != nil {
			t.Fatal(e)
		}
		if state != "pending" || reason != "owner_retry" || attempts != 0 || round != 2 || deadline.After(now.Add(24*time.Hour)) || event != before {
			t.Errorf("after the retry: %s %s attempts=%d round=%d deadline=%v", state, reason, attempts, round, deadline)
		}
	}
	// The expired one's round may not outlast its 30 days.
	var deadline time.Time
	_ = s.deps.DB.QueryRow(ctx, `SELECT deadline_at FROM app_event_deliveries WHERE id=$1`, expired).Scan(&deadline)
	if deadline.After(now.Add(24*time.Hour+time.Second)) || deadline.After(now.Add(-29*24*time.Hour).Add(30*24*time.Hour+time.Second)) {
		t.Errorf("the retried round outlasts the retention: %v", deadline)
	}
	waiting := queue(t, s, store, id, 1, "pending", *now)
	for name, delivery := range map[string]uuid.UUID{
		"accepted":  queue(t, s, store, id, 1, "accepted", *now),
		"cancelled": queue(t, s, store, id, 1, "cancelled", *now),
		"too old":   queue(t, s, store, id, 1, "failed", now.Add(-31*24*time.Hour)),
		"pending":   waiting,
	} {
		if _, e := s.WebhookDeliveryAction(ctx, user, store, parent, id, delivery, "retry"); !errors.Is(e, ErrWebhookConflict) {
			t.Errorf("%s retried: %v", name, e)
		}
	}
	if _, e := s.WebhookDeliveryAction(ctx, user, store, parent, id, uuid.New(), "retry"); !errors.Is(e, ErrWebhookNotFound) {
		t.Errorf("an unknown delivery retried: %v", e)
	}
	// Deliver now makes a waiting delivery due, and nothing else.
	if _, e := s.deps.DB.Exec(ctx, `UPDATE app_event_deliveries SET next_attempt_at=$2 WHERE id=$1`, waiting, now.Add(time.Hour)); e != nil {
		t.Fatal(e)
	}
	if _, e := s.WebhookDeliveryAction(ctx, user, store, parent, id, waiting, "deliver"); e != nil {
		t.Fatalf("deliver now: %v", e)
	}
	var due time.Time
	if e := s.deps.DB.QueryRow(ctx, `SELECT next_attempt_at FROM app_event_deliveries WHERE id=$1 AND state='pending'`, waiting).Scan(&due); e != nil || due.After(*now) {
		t.Errorf("after deliver now: %v %v", due, e)
	}
	// Under another grant (a new command since), a failure is not replayed.
	in.ExpectedRevision, in.Name = 1, "ERP 2"
	if _, e := s.CommandWebhook(ctx, user, store, parent, id, in); e != nil {
		t.Fatal(e)
	}
	old := queue(t, s, store, id, 1, "failed", *now)
	if _, e := s.WebhookDeliveryAction(ctx, user, store, parent, id, old, "retry"); !errors.Is(e, ErrWebhookConflict) {
		t.Errorf("a failure of an earlier grant retried: %v", e)
	}
	// A test notification queues once per event ID.
	event := uuid.New()
	for range 2 {
		if _, e := s.WebhookDeliveryAction(ctx, user, store, parent, id, event, "test"); e != nil {
			t.Fatal(e)
		}
	}
	var count int
	var body string
	if e := s.deps.DB.QueryRow(ctx, `SELECT count(*),max(body) FROM app_event_deliveries WHERE application_id=$1 AND event_id=$2 AND topic='app.test' AND revision=2 AND state='pending'`, id, event).Scan(&count, &body); e != nil || count != 1 {
		t.Fatalf("test notifications: %d %v", count, e)
	}
	want := `{"id":"` + event.String() + `","version":1,"type":"app.test","store_id":"` + store.String() + `","time":"` + now.Format(time.RFC3339) + `","resource":{"id":0}}`
	if body != want {
		t.Errorf("test body %s, want %s", body, want)
	}
}

// Delivery records: newest first, 100 per page with an opaque cursor bound to the webhook; the capacity
// warning names the event a full queue refused. Nothing of the body or the destination is in them.
func TestWebhookDeliveryRecordsPage(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	parent := integrationWith(t, s, user, store, *now, "products.read").Credential.ID
	id, other := uuid.New(), uuid.New()
	if _, e := s.CommandWebhook(ctx, user, store, parent, id, activeHook("product.changed")); e != nil {
		t.Fatal(e)
	}
	oldest := queue(t, s, store, id, 1, "failed", now.Add(-2*time.Hour))
	if _, e := db.Exec(ctx, `UPDATE app_event_deliveries SET last_status=503,reason='http_status' WHERE id=$1`, oldest); e != nil {
		t.Fatal(e)
	}
	for i := range 100 {
		queue(t, s, store, id, 1, "accepted", now.Add(-time.Hour+time.Duration(i)*time.Second))
	}
	first, e := s.WebhookDeliveries(ctx, user, store, parent, id, "")
	if e != nil || len(first.Items) != 100 || first.NextCursor == "" || first.Items[0].CreatedAt.Before(first.Items[99].CreatedAt) || first.CaptureWarning != nil {
		t.Fatalf("first page: %d items, cursor %q, %v", len(first.Items), first.NextCursor, e)
	}
	second, e := s.WebhookDeliveries(ctx, user, store, parent, id, first.NextCursor)
	if e != nil || len(second.Items) != 1 || second.NextCursor != "" {
		t.Fatalf("second page: %+v %v", second, e)
	}
	if r := second.Items[0]; r.DeliveryID != oldest || r.State != "failed" || r.Attempts != 6 || r.RoundAttempts != 6 || r.HTTPStatus != 503 || r.Reason != "http_status" || r.Topic != "product.changed" || r.Due != nil || r.EventID == uuid.Nil {
		t.Fatalf("the failed delivery's record: %+v", r)
	}
	if raw, _ := json.Marshal(first); bytes.Contains(raw, []byte("erp.example")) || bytes.Contains(raw, []byte(`"body"`)) {
		t.Fatalf("delivery records carry the destination or a body: %s", raw)
	}
	if _, e := s.CommandWebhook(ctx, user, store, parent, other, activeHook("product.changed")); e != nil {
		t.Fatal(e)
	}
	for name, cursor := range map[string]string{"malformed": "not a cursor!", "another webhook's": first.NextCursor, "forged": base64.RawURLEncoding.EncodeToString([]byte(`["x",1,"y"]`)), "long": strings.Repeat("a", 257)} {
		hook := id
		if name == "another webhook's" {
			hook = other
		}
		if _, e := s.WebhookDeliveries(ctx, user, store, parent, hook, cursor); !errors.Is(e, ErrInvalid) {
			t.Errorf("%s cursor: %v", name, e)
		}
	}
	event := uuid.New()
	if _, e := db.Exec(ctx, `UPDATE application_installations SET warning_event_id=$2,warning_at=$3 WHERE id=$1`, id, event, *now); e != nil {
		t.Fatal(e)
	}
	page, e := s.WebhookDeliveries(ctx, user, store, parent, id, "")
	if e != nil || page.CaptureWarning == nil || page.CaptureWarning.EventID != event || page.CaptureWarning.Reason != "capacity" {
		t.Fatalf("capacity warning: %+v %v", page.CaptureWarning, e)
	}
	peer, _, _, peerID, _ := fixture(t)
	if _, e := peer.WebhookDeliveries(ctx, user, peerID, parent, id, ""); !errors.Is(e, ErrForbidden) {
		t.Fatalf("another store: %v", e)
	}
}

// The state writes take only an expected revision. They keep the name, topics and (unless removing) the
// sealed destination, and end what was queued under the earlier revision.
func TestWebhookStateWritesKeepItsGrant(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := context.Background()
	parent := integrationWith(t, s, user, store, *now, "products.read", "inventory.read").Credential.ID
	id := uuid.New()
	in := activeHook("inventory.changed", "product.changed")
	in.Name = "ERP sync"
	if _, e := s.CommandWebhook(ctx, user, store, parent, id, in); e != nil {
		t.Fatal(e)
	}
	config := func() (sealed []byte) {
		t.Helper()
		if e := db.QueryRow(ctx, `SELECT config FROM application_installations WHERE id=$1`, id).Scan(&sealed); e != nil {
			t.Fatal(e)
		}
		return
	}
	sealed := config()
	// Refusals change nothing.
	for name, c := range map[string]struct {
		user, store, id uuid.UUID
		revision        int64
		state           string
		want            error
	}{
		"unknown state":   {user, store, id, 1, "deleted", ErrInvalid},
		"stale revision":  {user, store, id, 0, "paused", ErrWebhookConflict},
		"non-owner":       {uuid.New(), store, id, 1, "paused", ErrForbidden},
		"unknown webhook": {user, store, uuid.New(), 1, "paused", ErrWebhookNotFound},
	} {
		if _, e := s.SetWebhookState(ctx, c.user, c.store, parent, c.id, c.revision, c.state); !errors.Is(e, c.want) {
			t.Errorf("%s: %v, want %v", name, e, c.want)
		}
	}
	if got, e := s.Webhook(ctx, user, store, parent, id); e != nil || got.Status != "active" || got.Revision != 1 {
		t.Fatalf("after the refusals: %+v %v", got, e)
	}
	queued := queue(t, s, store, id, 1, "pending", *now)
	paused, e := s.SetWebhookState(ctx, user, store, parent, id, 1, "paused")
	if e != nil || paused.Status != "paused" || paused.Revision != 2 || paused.Name != "ERP sync" || !slices.Equal(paused.Topics, []string{"inventory.changed", "product.changed"}) || paused.IntegrationID != parent {
		t.Fatalf("pause %+v %v", paused, e)
	}
	if !bytes.Equal(config(), sealed) {
		t.Fatal("pause changed the destination")
	}
	if state, reason := queuedState(t, s, queued); state != "cancelled" || reason != "grant_changed" {
		t.Fatalf("queued delivery after pause: %s %s", state, reason)
	}
	// Pausing again is a command like any other: it raises the revision.
	if again, e := s.SetWebhookState(ctx, user, store, parent, id, 2, "paused"); e != nil || again.Status != "paused" || again.Revision != 3 {
		t.Fatalf("pause again %+v %v", again, e)
	}
	resumed, e := s.SetWebhookState(ctx, user, store, parent, id, 3, "active")
	if e != nil || resumed.Status != "active" || resumed.Revision != 4 || !bytes.Equal(config(), sealed) {
		t.Fatalf("resume %+v %v", resumed, e)
	}
	removed, e := s.SetWebhookState(ctx, user, store, parent, id, 4, "removed")
	if e != nil || removed.Status != "removed" || removed.Revision != 5 || removed.Name != "ERP sync" {
		t.Fatalf("remove %+v %v", removed, e)
	}
	if config() != nil {
		t.Fatal("removal kept the destination")
	}
	for _, state := range []string{"paused", "active", "removed"} {
		if _, e = s.SetWebhookState(ctx, user, store, parent, id, 5, state); !errors.Is(e, ErrWebhookConflict) {
			t.Errorf("%s a removed webhook: %v", state, e)
		}
	}
	// A store that is leaving can still take a grant back, and give none.
	leaving := uuid.New()
	if _, e = s.CommandWebhook(ctx, user, store, parent, leaving, activeHook("product.changed")); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(ctx, `INSERT INTO store_exit(singleton) VALUES (true)`); e != nil {
		t.Fatal(e)
	}
	if _, e = s.SetWebhookState(ctx, user, store, parent, leaving, 1, "paused"); e != nil {
		t.Errorf("pause while leaving: %v", e)
	}
	if _, e = s.SetWebhookState(ctx, user, store, parent, leaving, 2, "active"); !errors.Is(e, ErrForbidden) {
		t.Errorf("resume while leaving: %v", e)
	}
}

func TestSupportAlertRequiresReadScope(t *testing.T) {
	s, _, user, store, now := fixture(t)
	ctx := t.Context()
	denied := integrationWith(t, s, user, store, *now, "products.read")
	read := integrationWith(t, s, user, store, *now, "support.read")
	hook := activeHook("support.alert")
	if _, err := s.CommandWebhook(ctx, user, store, denied.Credential.ID, uuid.New(), hook); !errors.Is(err, ErrScope) {
		t.Fatal(err)
	}
	if _, err := s.CommandWebhook(ctx, user, store, read.Credential.ID, uuid.New(), hook); err != nil {
		t.Fatal(err)
	}
}
