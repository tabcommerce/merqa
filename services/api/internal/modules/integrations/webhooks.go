package integrations

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/publichttp"
)

var (
	// ErrWebhookConflict: the expected revision is stale, the webhook was removed, or its state refuses the action.
	ErrWebhookConflict = errors.New("webhook changed or was removed; refresh its recorded state")
	ErrWebhookNotFound = errors.New("webhook or delivery not found")
)

var signingSecret = regexp.MustCompile(`^[A-Za-z0-9_-]{32,256}$`)

// deliveryRound is how long one round of attempts may take; Jobs enforces it (application-events.md "Retries").
const deliveryRound = 24 * time.Hour

// testTopic is the owner's test notification of a webhook.
const testTopic = "app.test"

// WebhookCommand creates a webhook (expected revision 0) or changes it at its expected revision.
type WebhookCommand struct {
	ExpectedRevision int64    `json:"expected_revision" minimum:"0" doc:"0 creates the webhook"`
	Name             string   `json:"name" minLength:"1" maxLength:"80"`
	State            string   `json:"state" enum:"active,paused,removed"`
	Topics           []string `json:"topics" minItems:"1" maxItems:"17" uniqueItems:"true"`
	CallbackURL      string   `json:"callback_url" maxLength:"2048" doc:"With signing_secret: sets the destination; empty keeps the current one"`
	SigningSecret    string   `json:"signing_secret" maxLength:"256" doc:"With callback_url; never returned"`
}

// Webhook is one subscription of an integration: the topics it receives and the state of its
// destination. The callback URL and signing secret are stored sealed and never returned.
type Webhook struct {
	ID            uuid.UUID `json:"id"`
	IntegrationID uuid.UUID `json:"integration_id"`
	Name          string    `json:"name"`
	Topics        []string  `json:"topics"`
	DesiredState  string    `json:"desired_state" enum:"active,paused,removed"`
	Status        string    `json:"status" enum:"setup_required,active,paused,removed" doc:"setup_required: paused without a callback URL and signing secret"`
	Revision      int64     `json:"revision"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func webhook(r sqlc.ApplicationInstallation) Webhook {
	status := r.DesiredState
	if status != "removed" && r.Config == nil {
		status = "setup_required"
	}
	return Webhook{ID: r.ID, IntegrationID: r.TokenID.Bytes, Name: r.Name, Topics: r.Topics, DesiredState: r.DesiredState, Status: status, Revision: r.Revision, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

// webhookRow is a webhook of the integration as stored; one of another integration is not found.
func webhookRow(ctx context.Context, q *sqlc.Queries, store, integration, id uuid.UUID) (sqlc.ApplicationInstallation, error) {
	r, e := q.GetApplication(ctx, id)
	if errors.Is(e, pgx.ErrNoRows) || (e == nil && (!r.TokenID.Valid || r.TokenID.Bytes != integration)) {
		return sqlc.ApplicationInstallation{}, ErrWebhookNotFound
	}
	return r, e
}

func (s *Service) ownedWebhook(ctx context.Context, user, store, integration, id uuid.UUID) (sqlc.ApplicationInstallation, error) {
	q := sqlc.New(s.deps.DB)
	if e := owner(ctx, q, user, store, true); e != nil {
		return sqlc.ApplicationInstallation{}, e
	}
	if _, e := integrationRow(ctx, q, store, integration); errors.Is(e, ErrNotFound) {
		return sqlc.ApplicationInstallation{}, ErrWebhookNotFound
	} else if e != nil {
		return sqlc.ApplicationInstallation{}, e
	}
	return webhookRow(ctx, q, store, integration, id)
}

// Webhook reads one webhook of an integration.
func (s *Service) Webhook(ctx context.Context, user, store, integration, id uuid.UUID) (Webhook, error) {
	r, e := s.ownedWebhook(ctx, user, store, integration, id)
	return webhook(r), e
}

// Integration is an integration with the webhooks it still has.
type Integration struct {
	Credential
	Webhooks []Webhook
}

// Integrations lists the store's integrations, newest first, each with its webhooks that are not removed.
func (s *Service) Integrations(ctx context.Context, user, store uuid.UUID) ([]Integration, error) {
	credentials, e := s.List(ctx, user, store)
	if e != nil {
		return nil, e
	}
	rows, e := sqlc.New(s.deps.DB).ListApplications(ctx)
	if e != nil {
		return nil, e
	}
	out := make([]Integration, 0, len(credentials))
	for _, c := range credentials {
		out = append(out, Integration{Credential: c, Webhooks: integrationWebhooks(rows, c.ID)})
	}
	return out, nil
}

// Integration reads one integration with its webhooks that are not removed.
func (s *Service) Integration(ctx context.Context, user, store, id uuid.UUID) (Integration, error) {
	c, e := s.Get(ctx, user, store, id)
	if e != nil {
		return Integration{}, e
	}
	rows, e := sqlc.New(s.deps.DB).ListIntegrationWebhooks(ctx, pgtype.UUID{Bytes: id, Valid: true})
	if e != nil {
		return Integration{}, e
	}
	return Integration{Credential: c, Webhooks: integrationWebhooks(rows, id)}, nil
}

func integrationWebhooks(rows []sqlc.ApplicationInstallation, integration uuid.UUID) []Webhook {
	out := []Webhook{}
	for _, r := range rows {
		if r.DesiredState != "removed" && r.TokenID.Valid && r.TokenID.Bytes == integration {
			out = append(out, webhook(r))
		}
	}
	return out
}

// validCallback: HTTPS on the default port, a host that is not a private or reserved address, no
// userinfo or fragment (application-events.md "Destination"). No port is written at all, not even an
// empty one ("host:"), so one endpoint has one spelling. Jobs checks it again, with the resolved
// address, when it sends.
func validCallback(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && len(raw) <= 2048 && u.Scheme == "https" && u.Hostname() != "" && u.Port() == "" && !strings.HasSuffix(u.Host, ":") && u.User == nil && u.Fragment == "" &&
		!strings.ContainsFunc(raw, unicode.IsSpace) && publichttp.ValidateURL(raw) == nil
}

func validateWebhook(id uuid.UUID, in *WebhookCommand, app *Admission) error {
	if id == uuid.Nil || id.Version() != 4 || in.ExpectedRevision < 0 || !validName(&in.Name) || !slices.Contains([]string{"active", "paused", "removed"}, in.State) || len(in.Topics) < 1 || len(in.Topics) > len(Topics) {
		return ErrInvalid
	}
	in.Topics = slices.Clone(in.Topics)
	slices.Sort(in.Topics)
	for i, t := range in.Topics {
		if _, known := topicScope(t); !known || (i > 0 && in.Topics[i-1] == t) {
			return ErrInvalid
		}
	}
	// A destination is a URL and a secret together.
	if (in.CallbackURL == "") != (in.SigningSecret == "") || (in.SigningSecret != "" && !signingSecret.MatchString(in.SigningSecret)) {
		return ErrInvalid
	}
	if in.CallbackURL != "" && !validCallback(in.CallbackURL) {
		if app == nil || app.ClientID == nil || !externalapp.DevelopmentWebhook(*app.ClientID, in.CallbackURL, os.Getenv("APP_ENV") == "development") {
			return ErrInvalid
		}
	}
	if in.State == "removed" && in.CallbackURL != "" {
		return ErrInvalid
	}
	return nil
}

// destination is where a webhook's events go and the secret they are signed with. It is stored only
// sealed, with the identity of the webhook it belongs to, so a sealed value moved to another row does not
// open for it. Jobs (appdelivery) opens the same document to send.
type destination struct {
	Webhook uuid.UUID `json:"application_id"`
	URL     string    `json:"url"`
	Secret  string    `json:"secret"`
}

func (s *Service) seal(d destination) ([]byte, error) {
	plain, e := json.Marshal(d)
	if e != nil {
		return nil, e
	}
	return s.deps.Sealing.Public().Seal(plain)
}

// CommandWebhook creates or changes a webhook of an integration at its expected revision, in one short
// store-serialized transaction: its sealed destination, its desired state, and the cancellation of what
// was queued under the earlier revision. The integration's scopes must cover the topics, whatever the
// state; a revoked integration takes no webhook.
func (s *Service) CommandWebhook(ctx context.Context, user, store, integration, id uuid.UUID, in WebhookCommand) (Webhook, error) {
	return s.commandWebhook(ctx, user, store, integration, id, in, nil)
}

func (s *Service) commandWebhook(ctx context.Context, user, store, integration, id uuid.UUID, in WebhookCommand, app *Admission) (Webhook, error) {
	if e := validateWebhook(id, &in, app); e != nil {
		return Webhook{}, e
	}
	var sealed []byte
	if in.CallbackURL != "" {
		var e error
		if sealed, e = s.seal(destination{Webhook: id, URL: in.CallbackURL, Secret: in.SigningSecret}); e != nil {
			return Webhook{}, e
		}
	}
	now := s.deps.Now()
	tx, e := s.deps.DB.Begin(ctx)
	if e != nil {
		return Webhook{}, e
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if _, e = q.LockIntegrationStore(ctx); e != nil {
		return Webhook{}, ErrForbidden
	}
	// Pausing and removing only take a grant back, so they stay open to a store that is leaving.
	var scopes []string
	var revoked bool
	var installation sqlc.ExternalApp
	if app == nil {
		if e = owner(ctx, q, user, store, in.State != "active"); e != nil {
			return Webhook{}, e
		}
		parent, e := integrationRow(ctx, q, store, integration)
		if e != nil {
			return Webhook{}, e
		}
		scopes, revoked = parent.Scopes, parent.RevokedAt.Valid
	} else {
		installation, e = appGrant(ctx, q, *app)
		if e != nil {
			return Webhook{}, e
		}
		scopes = installation.Scopes
	}
	old, e := q.GetApplication(ctx, id)
	fresh := errors.Is(e, pgx.ErrNoRows)
	if e != nil && !fresh {
		return Webhook{}, e
	}
	if !fresh && (!old.TokenID.Valid || old.TokenID.Bytes != integration) {
		return Webhook{}, ErrWebhookNotFound
	}
	if (fresh && in.ExpectedRevision != 0) || (!fresh && (old.Revision != in.ExpectedRevision || old.DesiredState == "removed")) {
		return Webhook{}, ErrWebhookConflict
	}
	if app != nil {
		if fresh && sealed == nil {
			return Webhook{}, ErrInvalid
		}
		if sealed != nil && !registeredCallback(installation.Metadata, in.CallbackURL) {
			return Webhook{}, ErrInvalid
		}

	}
	if revoked {
		// Revocation removed every webhook the integration had; it takes no new one.
		return Webhook{}, ErrConflict
	}
	if sealed == nil && !fresh {
		sealed = old.Config
	}
	if in.State == "removed" {
		sealed = nil
	}
	if in.State == "active" && sealed == nil {
		return Webhook{}, ErrInvalid
	}
	if in.State != "removed" {
		for _, topic := range in.Topics {
			if scope, _ := topicScope(topic); !slices.Contains(scopes, scope) {
				return Webhook{}, ErrScope
			}
		}
	}
	if app == nil && in.State == "active" && (fresh || old.DesiredState != "active" || old.Config == nil) {
		active, e := q.CountActiveSubscriptions(ctx, id)
		if e != nil {
			return Webhook{}, e
		}
		if active >= MaxActiveWebhooks {
			return Webhook{}, ErrInvalid
		}
	}
	var r sqlc.ApplicationInstallation
	if fresh {
		if e = q.PruneRemovedWebhooks(ctx, stamp(now.Add(-retention))); e != nil {
			return Webhook{}, e
		}
		if app == nil {
			count, e := q.CountApplications(ctx)
			if e != nil {
				return Webhook{}, e
			}
			if count >= MaxWebhooks {
				return Webhook{}, ErrInvalid
			}
		} else {
			counts, err := q.CountAppWebhooks(ctx, pgtype.UUID{Bytes: integration, Valid: true})
			if err != nil {
				return Webhook{}, err
			}
			if counts.Live >= 5 || counts.Identities >= 20 {
				return Webhook{}, ErrInvalid
			}
		}
		creator := user
		if app != nil {
			creator, e = q.AppWebhookCreator(ctx)
			if e != nil {
				return Webhook{}, e
			}
		}
		r, e = q.CreateApplication(ctx, sqlc.CreateApplicationParams{ID: id, CreatorID: creator, TokenID: pgtype.UUID{Bytes: integration, Valid: true}, Name: in.Name, Topics: in.Topics, DesiredState: in.State, Config: sealed, CreatedAt: now})
		if e != nil {
			return Webhook{}, e
		}
	} else {
		r, e = changeWebhook(ctx, q, id, in, sealed, now)
		if e != nil {
			return Webhook{}, e
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return Webhook{}, e
	}
	if app != nil {
		s.recordAppWebhook(ctx, *app, id, "command")
	} else {
		s.recordWebhook(ctx, user, store, id, "command")
	}
	return webhook(r), nil
}

// SetWebhookState pauses, resumes or removes a webhook at its expected revision and changes nothing
// else: the command is built from the recorded name and topics, without a destination. Resuming a
// webhook that never had a destination is refused.
func (s *Service) SetWebhookState(ctx context.Context, user, store, integration, id uuid.UUID, expectedRevision int64, state string) (Webhook, error) {
	r, e := s.ownedWebhook(ctx, user, store, integration, id)
	if e != nil {
		return Webhook{}, e
	}
	if r.Revision != expectedRevision || r.DesiredState == "removed" {
		return Webhook{}, ErrWebhookConflict
	}
	// CommandWebhook checks the revision again under the store lock, so a change in between is a conflict.
	return s.CommandWebhook(ctx, user, store, integration, id, WebhookCommand{ExpectedRevision: expectedRevision, Name: r.Name, State: state, Topics: r.Topics})
}

func (s *Service) recordWebhook(ctx context.Context, user, store, id uuid.UUID, action string) {
	if s.deps.Audit == nil {
		return
	}
	s.deps.Audit.Record(ctx, audit.Actor{UserID: user, StoreID: store}, audit.Write{Action: "webhook." + action, ResourceType: "webhook", ResourceID: id.String()}, nil)
}

// Delivery is the sanitized record of one event sent to one webhook: never its body, URL or response.
type Delivery struct {
	DeliveryID    uuid.UUID  `json:"delivery_id"`
	EventID       uuid.UUID  `json:"event_id"`
	Topic         string     `json:"topic"`
	State         string     `json:"state" enum:"pending,sending,retry,accepted,failed,expired,cancelled"`
	Attempts      int        `json:"attempts" doc:"Attempts in every round"`
	RoundAttempts int        `json:"round_attempts" doc:"Attempts in the current round (at most 6)"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	Due           *time.Time `json:"due" nullable:"true" doc:"When a pending or retrying delivery is next attempted; null otherwise"`
	HTTPStatus    int        `json:"http_status"`
	Reason        string     `json:"reason"`
}

// CaptureWarning says the webhook's queue was full and an event was not queued for it.
type CaptureWarning struct {
	EventID uuid.UUID `json:"event_id"`
	At      time.Time `json:"at"`
	Reason  string    `json:"reason" doc:"capacity: the webhook's queue was full and this event was not queued"`
}

// Deliveries is one page of a webhook's delivery records, newest first.
type Deliveries struct {
	NextCursor     string
	Items          []Delivery
	CaptureWarning *CaptureWarning
}

// deliveryCursor is the opaque keyset position after a page: the webhook, the last created_at
// (microseconds) and the last delivery ID.
func deliveryCursor(hook uuid.UUID, created time.Time, id uuid.UUID) string {
	raw, _ := json.Marshal([]any{hook.String(), created.UnixMicro(), id.String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func readCursor(hook uuid.UUID, cursor string) (time.Time, uuid.UUID, error) {
	raw, e := base64.RawURLEncoding.DecodeString(cursor)
	var page []json.RawMessage
	if e != nil || json.Unmarshal(raw, &page) != nil || len(page) != 3 {
		return time.Time{}, uuid.Nil, ErrInvalid
	}
	var owner, last string
	var micro int64
	if json.Unmarshal(page[0], &owner) != nil || json.Unmarshal(page[1], &micro) != nil || json.Unmarshal(page[2], &last) != nil || owner != hook.String() || micro <= 0 {
		return time.Time{}, uuid.Nil, ErrInvalid
	}
	id, e := uuid.Parse(last)
	if e != nil {
		return time.Time{}, uuid.Nil, ErrInvalid
	}
	return time.UnixMicro(micro).UTC(), id, nil
}

// WebhookDeliveries is up to 100 delivery records of a webhook, newest first, after the cursor.
func (s *Service) WebhookDeliveries(ctx context.Context, user, store, integration, id uuid.UUID, cursor string) (Deliveries, error) {
	if len(cursor) > 256 {
		return Deliveries{}, ErrInvalid
	}
	hook, e := s.ownedWebhook(ctx, user, store, integration, id)
	if e != nil {
		return Deliveries{}, e
	}
	return s.deliveryPage(ctx, hook, cursor)
}

func (s *Service) deliveryPage(ctx context.Context, hook sqlc.ApplicationInstallation, cursor string) (Deliveries, error) {
	id := hook.ID
	params := sqlc.ListApplicationDeliveriesParams{ApplicationID: pgtype.UUID{Bytes: id, Valid: true}}
	if cursor != "" {
		before, last, e := readCursor(id, cursor)
		if e != nil {
			return Deliveries{}, e
		}
		params.BeforeCreated, params.BeforeID = stamp(before), last
		params.Paged = true
	}
	rows, e := sqlc.New(s.deps.DB).ListApplicationDeliveries(ctx, params)
	if e != nil {
		return Deliveries{}, e
	}
	out := Deliveries{Items: make([]Delivery, 0, min(len(rows), 100))}
	if len(rows) > 100 {
		rows = rows[:100]
		last := rows[99]
		out.NextCursor = deliveryCursor(id, last.CreatedAt, last.ID)
	}
	for _, r := range rows {
		var due *time.Time
		if r.State == "pending" || r.State == "retry" {
			due = &r.NextAttemptAt
		}
		out.Items = append(out.Items, Delivery{DeliveryID: r.ID, EventID: r.EventID, Topic: r.Topic, State: r.State, Attempts: int(r.TotalAttempts), RoundAttempts: int(r.Attempts),
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Due: due, HTTPStatus: int(r.LastStatus), Reason: r.Reason})
	}
	if hook.WarningEventID.Valid && hook.WarningAt.Valid {
		out.CaptureWarning = &CaptureWarning{EventID: hook.WarningEventID.Bytes, At: hook.WarningAt.Time, Reason: "capacity"}
	}
	return out, nil
}

// testBody is the body of a test notification: the store body every topic has (application-events.md
// "Delivery protocol and network boundary"), about no resource.
func testBody(event, store uuid.UUID, at time.Time) (string, error) {
	raw, e := json.Marshal(struct {
		ID       uuid.UUID `json:"id"`
		Version  int       `json:"version"`
		Type     string    `json:"type"`
		StoreID  uuid.UUID `json:"store_id"`
		Time     string    `json:"time"`
		Resource struct {
			ID int64 `json:"id"`
		} `json:"resource"`
	}{ID: event, Version: 1, Type: testTopic, StoreID: store, Time: at.UTC().Format(time.RFC3339)})
	return string(raw), e
}

// WebhookDeliveryAction queues a test notification (key: its event ID), starts an owner's new round for
// a failed or expired delivery (retry), or makes a waiting delivery due now (deliver). The webhook must
// be active; Jobs sends within its next round. It answers with the first page of delivery records.
func (s *Service) WebhookDeliveryAction(ctx context.Context, user, store, integration, id, key uuid.UUID, action string) (Deliveries, error) {
	hook, e := s.ownedWebhook(ctx, user, store, integration, id)
	if e != nil {
		return Deliveries{}, e
	}
	if webhook(hook).Status != "active" {
		return Deliveries{}, ErrWebhookConflict
	}
	if key == uuid.Nil || !slices.Contains([]string{"test", "retry", "deliver"}, action) {
		return Deliveries{}, ErrInvalid
	}
	q := sqlc.New(s.deps.DB)
	now := s.deps.Now().UTC()
	target := pgtype.UUID{Bytes: id, Valid: true}
	switch action {
	case "test":
		if key.Version() != 4 {
			return Deliveries{}, ErrInvalid
		}
		body, e := testBody(key, store, now)
		if e != nil {
			return Deliveries{}, e
		}
		n, e := q.QueueApplicationTest(ctx, sqlc.QueueApplicationTestParams{EventID: key, ApplicationID: id, Revision: hook.Revision, Body: body, Now: stamp(now), DeadlineAt: stamp(now.Add(deliveryRound))})
		if e != nil {
			return Deliveries{}, e
		}
		if n == 0 {
			// Repeated (already queued), or the queue is full.
			queued, e := q.ApplicationTestQueued(ctx, sqlc.ApplicationTestQueuedParams{ApplicationID: target, EventID: key})
			if e != nil {
				return Deliveries{}, e
			}
			if !queued {
				return Deliveries{}, ErrWebhookConflict
			}
		}
	case "retry":
		if err := retryDelivery(ctx, q, store, target, hook, key, now); err != nil {
			return Deliveries{}, err
		}
	default:
		n, e := q.ExpediteApplicationDelivery(ctx, sqlc.ExpediteApplicationDeliveryParams{ApplicationID: target, ID: key, Now: now})
		if e != nil {
			return Deliveries{}, e
		}
		if n == 0 {
			return Deliveries{}, missingDelivery(ctx, q, store, target, key)
		}
	}
	s.recordWebhook(ctx, user, store, id, action)
	return s.WebhookDeliveries(ctx, user, store, integration, id, "")
}

// missingDelivery tells a delivery that is not this webhook's from one whose state refuses the action.
func missingDelivery(ctx context.Context, q *sqlc.Queries, store uuid.UUID, hook pgtype.UUID, id uuid.UUID) error {
	present, e := q.ApplicationDeliveryExists(ctx, sqlc.ApplicationDeliveryExistsParams{ApplicationID: hook, ID: id})
	if e != nil {
		return e
	}
	if !present {
		return ErrWebhookNotFound
	}
	return ErrWebhookConflict
}

func changeWebhook(ctx context.Context, q *sqlc.Queries, id uuid.UUID, in WebhookCommand, sealed []byte, now time.Time) (sqlc.ApplicationInstallation, error) {
	var r sqlc.ApplicationInstallation
	var e error
	if r, e = q.CommandApplication(ctx, sqlc.CommandApplicationParams{ID: id, Name: in.Name, Topics: in.Topics, DesiredState: in.State, Config: sealed, UpdatedAt: now, Revision: in.ExpectedRevision}); e != nil {
		return r, e
	}
	// What was queued under the earlier revision belongs to a grant that just ended.
	if e = q.CancelApplicationDeliveries(ctx, sqlc.CancelApplicationDeliveriesParams{ApplicationID: pgtype.UUID{Bytes: id, Valid: true}, Revision: r.Revision, Now: stamp(now)}); e != nil {
		return r, e
	}
	return r, nil
}

func retryDelivery(ctx context.Context, q *sqlc.Queries, store uuid.UUID, target pgtype.UUID, hook sqlc.ApplicationInstallation, key uuid.UUID, now time.Time) error {
	n, e := q.RetryApplicationDelivery(ctx, sqlc.RetryApplicationDeliveryParams{ApplicationID: target, ID: key, Revision: hook.Revision, Now: now})
	if e != nil {
		return e
	}
	if n == 0 {
		return missingDelivery(ctx, q, store, target, key)
	}
	return nil
}
