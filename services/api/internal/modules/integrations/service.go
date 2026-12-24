// Package integrations owns the store's integrations (public-admin-api.md "Integrations",
// application-events.md): an owner-created object with a name, explicit scopes, one mq_api_ key and
// any number of webhooks, plus the admission of public API requests made with that key.
package integrations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/sealedbox"
)

var (
	ErrInvalid      = errors.New("invalid integration credential request")
	ErrForbidden    = errors.New("only a current store owner can manage integration credentials")
	ErrUnauthorized = errors.New("integration credential is invalid, expired or revoked")
	ErrScope        = errors.New("integration credential does not grant this operation")
	ErrExists       = errors.New("credential exists; its secret cannot be retrieved, revoke it and create another")
	ErrNotFound     = errors.New("integration credential not found")
	ErrRate         = errors.New("integration request limit reached")
	ErrActive       = errors.New("credential is still active; revoke it first")
	ErrInUse        = errors.New("integration still has webhooks; remove them or revoke the integration first")
	// ErrConflict: the expected revision is stale, or the integration was revoked.
	ErrConflict = errors.New("integration changed or was revoked; refresh its recorded state")
)

// retention is how long a revoked or deleted integration, a removed webhook and their receipts and
// deliveries are kept before the next creation prunes them.
const retention = 90 * 24 * time.Hour

const RequestTimeout = 30 * time.Second
const LeaseDuration = 90 * time.Second

type RateError struct{ RetryAfter int }

func (e *RateError) Error() string { return ErrRate.Error() }
func (e *RateError) Unwrap() error { return ErrRate }

type Deps struct {
	// Sealing seals webhooks' destinations (application-events.md); Jobs opens them to send.
	Sealing *sealedbox.PrivateKey
	Audit   *audit.Log
	DB      *pgxpool.Pool
	Now     func() time.Time
	Logger  *slog.Logger
}
type Service struct{ deps Deps }

func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{deps: d}
}

type CreateRequest struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name" minLength:"1" maxLength:"80"`
	Scopes    []string  `json:"scopes" minItems:"1" maxItems:"24" uniqueItems:"true"`
	ExpiresAt time.Time `json:"expires_at"`
}

// UpdateRequest changes an integration's name and scopes at its expected revision; the key is untouched.
type UpdateRequest struct {
	ExpectedRevision int64    `json:"expected_revision" minimum:"1"`
	Name             string   `json:"name" minLength:"1" maxLength:"80"`
	Scopes           []string `json:"scopes" minItems:"1" maxItems:"24" uniqueItems:"true"`
}

// RotateRequest replaces an integration's key at its expected revision, with a new expiry.
type RotateRequest struct {
	ExpectedRevision int64     `json:"expected_revision" minimum:"1"`
	ExpiresAt        time.Time `json:"expires_at"`
}

// Credential is an integration's record: its name, scopes and what is known about its key. The key itself
// is never part of it.
type Credential struct {
	ID         uuid.UUID  `json:"id"`
	StoreID    uuid.UUID  `json:"store_id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	Revision   int64      `json:"revision"`
	Status     string     `json:"status" enum:"active,expired,revoked" doc:"expired: the key is refused until it is rotated; revoked: final"`
}
type Created struct {
	Webhooks   []Webhook  `json:"-"`
	Credential Credential `json:"credential"`
	Token      string     `json:"token"`
}
type Admission struct {
	Online         bool       `json:"-"`
	InstallationID *uuid.UUID `json:"-"`
	ClientID       *string    `json:"-"`
	Credential
	UserID    uuid.UUID `json:"-"`
	RequestID uuid.UUID `json:"-"`
}
type Request struct {
	ID         uuid.UUID  `json:"id"`
	TokenID    uuid.UUID  `json:"token_id"`
	Operation  string     `json:"operation"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Status     int        `json:"status"`
	State      string     `json:"state" enum:"running,finished,unknown"`
	// The credential's name, kept after the credential is deleted from the list.
	CredentialName string `json:"credential_name"`
}

func stamp(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
func optional(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}
func credential(store uuid.UUID, r sqlc.IntegrationToken, now time.Time) Credential {
	c := Credential{ID: r.ID, StoreID: store, Name: r.Name, Scopes: r.Scopes, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, RevokedAt: optional(r.RevokedAt), LastUsedAt: optional(r.LastUsedAt),
		Revision: r.Revision, Status: "active"}
	switch {
	case r.RevokedAt.Valid:
		c.Status = "revoked"
	case !r.ExpiresAt.After(now):
		c.Status = "expired"
	}
	return c
}
func digest(raw string) []byte { b := sha256.Sum256([]byte(raw)); return b[:] }
func owner(ctx context.Context, q *sqlc.Queries, user, store uuid.UUID, allowExit bool) error {
	r, e := q.IntegrationOwner(ctx, user)
	if e != nil {
		return e
	}
	if !r.Owner || (r.Exiting && !allowExit) {
		return ErrForbidden
	}
	return nil
}

// Catalog lists the permissions and topics available to this store's owner.
func (s *Service) Catalog(ctx context.Context, user, store uuid.UUID) (Catalog, error) {
	if err := owner(ctx, sqlc.New(s.deps.DB), user, store, true); err != nil {
		return Catalog{}, err
	}
	return PublishedCatalog(), nil
}

// validName trims a name and says whether it may be stored: 1–80 characters, no control characters.
func validName(name *string) bool {
	*name = strings.TrimSpace(*name)
	return *name != "" && utf8.RuneCountInString(*name) <= 80 && !strings.ContainsFunc(*name, unicode.IsControl)
}

// ownerScopes is the sorted copy of a scope selection an owner may hold: at least one published scope,
// none twice. ok is false for anything else, an unknown scope included.
func ownerScopes(in []string) (sorted []string, ok bool) {
	if len(in) == 0 || len(in) > len(OwnerScopes) {
		return nil, false
	}
	sorted = slices.Clone(in)
	slices.Sort(sorted)
	for i, v := range sorted {
		if !slices.Contains(OwnerScopes, v) || (i > 0 && sorted[i-1] == v) {
			return nil, false
		}
	}
	return sorted, true
}

// validExpiry: a key lives at least a day and at most MaxLifetimeDays from now.
func validExpiry(now, expires time.Time) bool {
	return !expires.Before(now.Add(24*time.Hour-time.Minute)) && !expires.After(now.Add(MaxLifetimeDays*24*time.Hour))
}

// newKey is a fresh 256-bit key with the public prefix, shown once and stored as its digest.
func newKey() (string, error) {
	secret := make([]byte, 32)
	if _, e := rand.Read(secret); e != nil {
		return "", e
	}
	return "mq_api_" + base64.RawURLEncoding.EncodeToString(secret), nil
}

// Create makes an integration and its key. The key is returned once and never again.
func (s *Service) Create(ctx context.Context, user, store uuid.UUID, in CreateRequest) (Created, error) {
	now := s.deps.Now().UTC()
	requested, ok := ownerScopes(in.Scopes)
	if in.ID == uuid.Nil || !validName(&in.Name) || !ok || !validExpiry(now, in.ExpiresAt) {
		return Created{}, ErrInvalid
	}
	tx, e := s.deps.DB.Begin(ctx)
	if e != nil {
		return Created{}, e
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if _, e = q.LockIntegrationStore(ctx); e != nil {
		return Created{}, ErrForbidden
	}
	if e = owner(ctx, q, user, store, false); e != nil {
		return Created{}, e
	}
	if _, e = q.GetIntegrationToken(ctx, in.ID); e == nil {
		return Created{}, ErrExists
	} else if !errors.Is(e, pgx.ErrNoRows) {
		return Created{}, e
	}
	cutoff := stamp(now.Add(-retention))
	if e = q.PruneRemovedWebhooks(ctx, cutoff); e != nil {
		return Created{}, e
	}
	if e = q.PruneIntegrationTokens(ctx, cutoff); e != nil {
		return Created{}, e
	}
	n, e := q.CountActiveIntegrationTokens(ctx, stamp(now))
	if e != nil {
		return Created{}, e
	}
	if n >= MaxIntegrations {
		return Created{}, ErrInvalid
	}
	raw, e := newKey()
	if e != nil {
		return Created{}, e
	}
	e = q.CreateIntegrationToken(ctx, sqlc.CreateIntegrationTokenParams{ID: in.ID, UserID: pgtype.UUID{Bytes: user, Valid: true}, Name: in.Name, Scopes: requested, TokenHash: digest(raw), CreatedAt: now, ExpiresAt: in.ExpiresAt})
	if e != nil {
		var pe *pgconn.PgError
		if errors.As(e, &pe) && pe.Code == "23505" {
			return Created{}, ErrExists
		}
		return Created{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return Created{}, e
	}
	s.record(ctx, user, store, in.ID, "integration.create")
	return Created{Token: raw, Credential: Credential{ID: in.ID, StoreID: store, Name: in.Name, Scopes: requested, CreatedAt: now, ExpiresAt: in.ExpiresAt, Revision: 1, Status: "active"}}, nil
}

// integrationRow is an owner's integration as stored, under the caller's transaction or pool; a deleted
// or unknown one is ErrNotFound.
func integrationRow(ctx context.Context, q *sqlc.Queries, store, id uuid.UUID) (sqlc.IntegrationToken, error) {
	r, e := q.GetIntegrationToken(ctx, id)
	if errors.Is(e, pgx.ErrNoRows) || (e == nil && r.DeletedAt.Valid) {
		return sqlc.IntegrationToken{}, ErrNotFound
	}
	return r, e
}

// Update changes an integration's name and scopes at its expected revision, in one store-serialized
// transaction. The scopes must still cover the topics its webhooks hold: narrow a webhook first.
func (s *Service) Update(ctx context.Context, user, store, id uuid.UUID, in UpdateRequest) (Credential, error) {
	requested, ok := ownerScopes(in.Scopes)
	if !validName(&in.Name) || !ok || in.ExpectedRevision < 1 {
		return Credential{}, ErrInvalid
	}
	tx, e := s.deps.DB.Begin(ctx)
	if e != nil {
		return Credential{}, e
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if _, e = q.LockIntegrationStore(ctx); e != nil {
		return Credential{}, ErrForbidden
	}
	if e = owner(ctx, q, user, store, false); e != nil {
		return Credential{}, e
	}
	old, e := integrationRow(ctx, q, store, id)
	if e != nil {
		return Credential{}, e
	}
	if old.RevokedAt.Valid || old.Revision != in.ExpectedRevision {
		return Credential{}, ErrConflict
	}
	topics, e := q.IntegrationWebhookTopics(ctx, pgtype.UUID{Bytes: id, Valid: true})
	if e != nil {
		return Credential{}, e
	}
	for _, topic := range topics {
		if scope, _ := topicScope(topic); !slices.Contains(requested, scope) {
			return Credential{}, ErrScope
		}
	}
	r, e := q.UpdateIntegrationToken(ctx, sqlc.UpdateIntegrationTokenParams{ID: id, Revision: in.ExpectedRevision, Name: in.Name, Scopes: requested})
	if e != nil {
		return Credential{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return Credential{}, e
	}
	s.record(ctx, user, store, id, "integration.update")
	return credential(store, r, s.deps.Now()), nil
}

// Rotate replaces an integration's key in place at its expected revision. The earlier key is refused from
// the commit on (a request it already admitted may finish); name, scopes, webhooks and receipts stay. The
// new key is returned once. An expired integration is renewed; a revoked one cannot be rotated.
func (s *Service) Rotate(ctx context.Context, user, store, id uuid.UUID, in RotateRequest) (Created, error) {
	now := s.deps.Now().UTC()
	if in.ExpectedRevision < 1 || !validExpiry(now, in.ExpiresAt) {
		return Created{}, ErrInvalid
	}
	tx, e := s.deps.DB.Begin(ctx)
	if e != nil {
		return Created{}, e
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if _, e = q.LockIntegrationStore(ctx); e != nil {
		return Created{}, ErrForbidden
	}
	if e = owner(ctx, q, user, store, false); e != nil {
		return Created{}, e
	}
	old, e := integrationRow(ctx, q, store, id)
	if e != nil {
		return Created{}, e
	}
	if old.RevokedAt.Valid || old.Revision != in.ExpectedRevision {
		return Created{}, ErrConflict
	}
	if !old.ExpiresAt.After(now) {
		// Renewing an expired integration makes it count again.
		n, e := q.CountActiveIntegrationTokens(ctx, stamp(now))
		if e != nil {
			return Created{}, e
		}
		if n >= MaxIntegrations {
			return Created{}, ErrInvalid
		}
	}
	raw, e := newKey()
	if e != nil {
		return Created{}, e
	}
	r, e := q.RotateIntegrationToken(ctx, sqlc.RotateIntegrationTokenParams{ID: id, Revision: in.ExpectedRevision, TokenHash: digest(raw), ExpiresAt: in.ExpiresAt})
	if e != nil {
		return Created{}, e
	}
	rows, e := q.ListIntegrationWebhooks(ctx, pgtype.UUID{Bytes: id, Valid: true})
	if e != nil {
		return Created{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return Created{}, e
	}
	s.record(ctx, user, store, id, "integration.rotate")
	return Created{Token: raw, Credential: credential(store, r, now), Webhooks: integrationWebhooks(rows, id)}, nil
}
func (s *Service) Get(ctx context.Context, user, store, id uuid.UUID) (Credential, error) {
	q := sqlc.New(s.deps.DB)
	if e := owner(ctx, q, user, store, true); e != nil {
		return Credential{}, e
	}
	r, e := integrationRow(ctx, q, store, id)
	return credential(store, r, s.deps.Now()), e
}
func (s *Service) List(ctx context.Context, user, store uuid.UUID) ([]Credential, error) {
	q := sqlc.New(s.deps.DB)
	if e := owner(ctx, q, user, store, true); e != nil {
		return nil, e
	}
	rows, e := q.ListIntegrationTokens(ctx)
	if e != nil {
		return nil, e
	}
	now := s.deps.Now()
	out := make([]Credential, 0, len(rows))
	for _, r := range rows {
		out = append(out, credential(store, r, now))
	}
	return out, nil
}

// Revoke ends an integration for good, idempotently: its key is refused from the commit on, its webhooks
// are removed with their sealed destinations, and what they had queued is not sent.
func (s *Service) Revoke(ctx context.Context, user, store, id uuid.UUID) error {
	tx, e := s.deps.DB.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if _, e = q.LockIntegrationStore(ctx); e != nil {
		return ErrForbidden
	}
	if e = owner(ctx, q, user, store, true); e != nil {
		return e
	}
	now := s.deps.Now()
	n, e := q.RevokeIntegrationToken(ctx, sqlc.RevokeIntegrationTokenParams{ID: id, Now: stamp(now)})
	if e != nil {
		return e
	}
	if n == 0 {
		return ErrNotFound
	}
	token := pgtype.UUID{Bytes: id, Valid: true}
	if e = q.RemoveIntegrationWebhooks(ctx, sqlc.RemoveIntegrationWebhooksParams{TokenID: token, Now: now}); e != nil {
		return e
	}
	if e = q.CancelIntegrationDeliveries(ctx, sqlc.CancelIntegrationDeliveriesParams{TokenID: token, Now: stamp(now)}); e != nil {
		return e
	}
	if e = tx.Commit(ctx); e != nil {
		return e
	}
	s.record(ctx, user, store, id, "integration.revoke")
	return nil
}

// Delete removes a revoked or expired integration from management. The row is
// kept (deleted_at) until the 90-day prune in Create, so request receipts keep
// its name and its ID is never reissued; audit events are never touched.
func (s *Service) Delete(ctx context.Context, user, store, id uuid.UUID) error {
	tx, e := s.deps.DB.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if _, e = q.LockIntegrationStore(ctx); e != nil {
		return ErrForbidden
	}
	if e = owner(ctx, q, user, store, true); e != nil {
		return e
	}
	r, e := q.GetIntegrationToken(ctx, id)
	if errors.Is(e, pgx.ErrNoRows) || (e == nil && r.DeletedAt.Valid) {
		return ErrNotFound
	}
	if e != nil {
		return e
	}
	now := s.deps.Now()
	if !r.RevokedAt.Valid && r.ExpiresAt.After(now) {
		return ErrActive
	}
	// An expired integration may still have webhooks: they are removed first, or the
	// integration is revoked, which removes them.
	inUse, e := q.IntegrationTokenInUse(ctx, pgtype.UUID{Bytes: id, Valid: true})
	if e != nil {
		return e
	}
	if inUse {
		return ErrInUse
	}
	if _, e = q.DeleteIntegrationToken(ctx, sqlc.DeleteIntegrationTokenParams{ID: id, Now: stamp(now)}); e != nil {
		return e
	}
	if e = tx.Commit(ctx); e != nil {
		return e
	}
	s.record(ctx, user, store, id, "integration.delete")
	return nil
}
func (s *Service) Begin(ctx context.Context, raw, scope, operation string, request uuid.UUID) (Admission, error) {
	return s.begin(ctx, raw, scope, operation, request, "")
}

// BeginMCP takes its origin from the server configuration, never a request
// header. Existing owner keys remain valid on both transports.
func (s *Service) BeginMCP(ctx context.Context, raw, scope, operation string, request uuid.UUID, origin string) (Admission, error) {
	if origin == "" && !strings.HasPrefix(raw, "mq_api_") {
		return Admission{}, ErrUnauthorized
	}
	return s.begin(ctx, raw, scope, "mcp."+operation, request, strings.TrimSuffix(origin, "/")+"/mcp")
}

func (s *Service) begin(ctx context.Context, raw, scope, operation string, request uuid.UUID, resource string) (Admission, error) {
	online := strings.HasPrefix(raw, "mq_on_") && len(raw) == 49
	app := online || strings.HasPrefix(raw, "mq_at_") && len(raw) == 49
	if resource != "" {
		app = strings.HasPrefix(raw, "mq_mc_") && len(raw) == 49
	}
	if !app && (!strings.HasPrefix(raw, "mq_api_") || len(raw) != 50) {
		return Admission{}, ErrUnauthorized
	}
	if request == uuid.Nil || operation == "" || len(operation) > 100 {
		return Admission{}, ErrInvalid
	}
	initial, e := admissionToken(ctx, sqlc.New(s.deps.DB), digest(raw), online)
	if errors.Is(e, pgx.ErrNoRows) {
		return Admission{}, ErrUnauthorized
	}
	if e != nil {
		return Admission{}, e
	}
	if app != (initial.Kind == "app") {
		return Admission{}, ErrUnauthorized
	}
	// Refusals first, without the store row: a revoked, expired or over-budget credential is
	// answered from unlocked reads and never queues behind admissions. Budgets only fill up within
	// a window, so an unlocked read that shows one spent is still spent. The locked path below
	// re-checks everything for requests that may be admitted.
	if refused := s.refuseEarly(ctx, initial, scope); refused != nil {
		return Admission{}, refused
	}
	tx, e := s.deps.DB.Begin(ctx)
	if e != nil {
		return Admission{}, e
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if _, e = q.LockIntegrationStore(ctx); e != nil {
		return Admission{}, e
	}
	r, e := admissionToken(ctx, q, digest(raw), online)
	if errors.Is(e, pgx.ErrNoRows) {
		return Admission{}, ErrUnauthorized
	}
	if e != nil {
		return Admission{}, e
	}
	now, e := s.admissionTime(ctx, q, r)
	if e != nil {
		return Admission{}, e
	}
	if app != (r.Kind == "app") || r.DeletedAt.Valid || r.RevokedAt.Valid || !r.ExpiresAt.After(now) {
		return Admission{}, ErrUnauthorized
	}
	store, e := q.InstanceID(ctx)
	if e != nil {
		return Admission{}, e
	}
	var result Admission
	var confirm bool
	if app {
		installation, err := q.ExternalAppAdmission(ctx, r.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return Admission{}, ErrUnauthorized
		}
		if err != nil {
			return Admission{}, err
		}
		if resource != "" {
			// The same database can move to another Admin origin. Verify the
			// grant's exact resource before recording quota use or confirming it.
			a, err := q.ExternalAppByClient(ctx, installation.ClientID)
			if err != nil {
				return Admission{}, err
			}
			var approved struct {
				Resource string `json:"resource"`
			}
			if a.TokenID != r.ID || json.Unmarshal(a.Metadata, &approved) != nil || approved.Resource != resource {
				return Admission{}, ErrUnauthorized
			}
		}
		result.InstallationID = &installation.ID
		result.ClientID = &installation.ClientID
		if online {
			if !onlineOperation(scope, operation) {
				return Admission{}, ErrScope
			}
			result.Online = true
			r.Scopes = slices.DeleteFunc(r.Scopes, func(scope string) bool { return !slices.Contains(installation.Scopes, scope) })
		} else {
			r.Scopes = installation.Scopes
			confirm = !installation.Confirmed
		}
	} else if e = owner(ctx, q, r.UserID.Bytes, store, false); errors.Is(e, ErrForbidden) {
		return Admission{}, ErrUnauthorized
	} else if e != nil {
		return Admission{}, e
	}
	if scope != "" && !slices.Contains(r.Scopes, scope) {
		return Admission{}, ErrScope
	}
	capacity, e := q.IntegrationConcurrency(ctx, sqlc.IntegrationConcurrencyParams{TokenID: r.ID, Now: stamp(now)})
	if e != nil {
		return Admission{}, e
	}
	if capacity.StoreCount >= 4 || capacity.TokenCount >= 2 {
		return Admission{}, &RateError{RetryAfter: 2}
	}
	window := now.Truncate(time.Minute)
	retry := int(window.Add(time.Minute).Sub(now).Seconds()) + 1
	if r.QuotaWindow.Equal(window) && r.QuotaUsed >= 120 {
		return Admission{}, &RateError{RetryAfter: retry}
	}
	quota, e := q.GetIntegrationStoreQuota(ctx)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return Admission{}, e
	}
	if e == nil && quota.QuotaWindow.Equal(window) && quota.QuotaUsed >= 300 {
		return Admission{}, &RateError{RetryAfter: retry}
	}
	if confirm {
		if e = q.ConfirmExternalAppAccess(ctx, *result.InstallationID); e != nil {
			return Admission{}, e
		}
	}
	if e = q.UseIntegrationStoreQuota(ctx, window); e != nil {
		return Admission{}, e
	}
	if e = q.UseIntegrationTokenQuota(ctx, sqlc.UseIntegrationTokenQuotaParams{ID: r.ID, Now: stamp(now), QuotaAt: stamp(window)}); e != nil {
		return Admission{}, e
	}
	if e = q.CreateIntegrationRequest(ctx, sqlc.CreateIntegrationRequestParams{ID: request, TokenID: r.ID, Operation: operation, StartedAt: now, LeaseUntil: now.Add(LeaseDuration)}); e != nil {
		return Admission{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return Admission{}, e
	}
	// Request history is trimmed after the commit, outside the store lock; a failure only
	// leaves a few more receipts until the next admission.
	if e = sqlc.New(s.deps.DB).PruneIntegrationRequests(ctx, stamp(now)); e != nil && s.deps.Logger != nil {
		s.deps.Logger.Warn("trimming integration request history failed", "store_id", store, "error", e)
	}
	result.Credential = credential(store, r, now)
	result.UserID = r.UserID.Bytes
	result.RequestID = request
	return result, nil
}

func (s *Service) admissionTime(ctx context.Context, q *sqlc.Queries, t sqlc.IntegrationToken) (time.Time, error) {
	if t.Kind == "app" {
		clock, e := q.ExternalAppClock(ctx)
		return clock.Time.UTC(), e
	}
	return s.deps.Now().UTC(), nil
}

// refuseEarly answers the refusals that need no lock: an unusable credential, a spent token or
// store minute budget, or a full concurrency allowance. nil means "take the lock and decide".
func (s *Service) refuseEarly(ctx context.Context, t sqlc.IntegrationToken, scope string) error {
	q := sqlc.New(s.deps.DB)
	now, e := s.admissionTime(ctx, q, t)
	if e != nil {
		return e
	}
	if t.DeletedAt.Valid || t.RevokedAt.Valid || !t.ExpiresAt.After(now) {
		return ErrUnauthorized
	}
	if scope != "" && !slices.Contains(t.Scopes, scope) {
		return ErrScope
	}
	window := now.Truncate(time.Minute)
	retry := int(window.Add(time.Minute).Sub(now).Seconds()) + 1
	if t.QuotaWindow.Equal(window) && t.QuotaUsed >= 120 {
		return &RateError{RetryAfter: retry}
	}
	if quota, e := q.GetIntegrationStoreQuota(ctx); e == nil && quota.QuotaWindow.Equal(window) && quota.QuotaUsed >= 300 {
		return &RateError{RetryAfter: retry}
	}
	if capacity, e := q.IntegrationConcurrency(ctx, sqlc.IntegrationConcurrencyParams{TokenID: t.ID, Now: stamp(now)}); e == nil && (capacity.StoreCount >= 4 || capacity.TokenCount >= 2) {
		return &RateError{RetryAfter: 2}
	}
	return nil
}

func (s *Service) Finish(ctx context.Context, a Admission, status int) {
	if status < 100 || status > 599 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	e := sqlc.New(s.deps.DB).FinishIntegrationRequest(ctx, sqlc.FinishIntegrationRequestParams{ID: a.RequestID, Now: stamp(s.deps.Now()), Status: int32(status)})
	if e != nil && s.deps.Logger != nil {
		s.deps.Logger.Error("integration completion not recorded", "store_id", a.StoreID, "request_id", a.RequestID, "error", e)
	}
}
func (s *Service) Requests(ctx context.Context, user, store uuid.UUID) ([]Request, error) {
	q := sqlc.New(s.deps.DB)
	if e := owner(ctx, q, user, store, true); e != nil {
		return nil, e
	}
	rows, e := q.ListIntegrationRequests(ctx)
	if e != nil {
		return nil, e
	}
	now := s.deps.Now()
	out := make([]Request, 0, len(rows))
	for _, r := range rows {
		state := "running"
		if r.FinishedAt.Valid {
			state = "finished"
		} else if !r.LeaseUntil.After(now) {
			state = "unknown"
		}
		out = append(out, Request{ID: r.ID, TokenID: r.TokenID, Operation: r.Operation, StartedAt: r.StartedAt, FinishedAt: optional(r.FinishedAt), Status: int(r.Status), State: state, CredentialName: r.TokenName})
	}
	return out, nil
}

func (s *Service) record(ctx context.Context, user, store, id uuid.UUID, action string) {
	if s.deps.Audit != nil {
		s.deps.Audit.Record(ctx, audit.Actor{UserID: user, StoreID: store, IntegrationID: id}, audit.Write{Action: action, ResourceType: "integration", ResourceID: id.String()}, nil)
	}
}
