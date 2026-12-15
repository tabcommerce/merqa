package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

const SupportSubject = "support@merqa.invalid"
const supportPrefix = "support."

func (t hostTicket) validPrincipal() bool {
	if t.Role == "" {
		return t.Sub != SupportSubject && t.Scope == "" && t.Act == ""
	}
	return t.Role == "support" && t.Sub == SupportSubject && (t.Scope == "view" || t.Scope == "edit") &&
		strings.TrimSpace(t.Act) != "" && strings.IndexFunc(t.Act, unicode.IsControl) < 0
}

// One process owns the store. A restart revokes all support grants locally.
// No account ID, database session, background cleanup or reusable ticket.
type supportSessions struct {
	mu     sync.Mutex
	active map[[32]byte]supportSession
}

type supportSession struct {
	store            uuid.UUID
	key              [32]byte
	name, scope, jti string
	expires          time.Time
	previews         *SupportPreviews
}

func (a supportSession) event(action string) sqlc.InsertAuditEventParams {
	changes, _ := json.Marshal(map[string]any{"v": 2, "support_name": a.name, "scope": a.scope})
	return sqlc.InsertAuditEventParams{Action: action, ResourceType: "host_ticket", ResourceID: a.jti, Changes: changes, Outcome: "succeeded"}
}

func (s *Service) startSupport(ctx context.Context, tx pgx.Tx, trust sqlc.GetHostSSOTrustRow, t hostTicket, now time.Time) (Session, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Session{}, err
	}
	session := Session{Token: supportPrefix + base64.RawURLEncoding.EncodeToString(raw), ExpiresAt: now.Add(time.Hour)}
	grant := supportSession{store: trust.StoreID, key: [32]byte(trust.PublicKey), name: strings.TrimSpace(t.Act), scope: t.Scope, jti: t.Jti, expires: session.ExpiresAt, previews: &SupportPreviews{ExpiresAt: session.ExpiresAt}}
	if err := sqlc.New(tx).InsertAuditEvent(ctx, grant.event(HostSignInAction)); err != nil {
		return Session{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Session{}, err
	}
	s.support.mu.Lock()
	defer s.support.mu.Unlock()
	if s.support.active == nil {
		s.support.active = make(map[[32]byte]supportSession)
	}
	for hash, g := range s.support.active {
		if !now.Before(g.expires) {
			delete(s.support.active, hash)
		}
	}
	s.support.active[sha256.Sum256([]byte(session.Token))] = grant
	return session, nil
}

// ResolveAdmin is only for the guarded browser router. Other account consumers
// (including provider enrollment) continue to use Resolve.
func (s *Service) ResolveAdmin(ctx context.Context, token string, store uuid.UUID) (Access, error) {
	if !strings.HasPrefix(token, supportPrefix) {
		return s.Resolve(ctx, token, store)
	}
	hash := sha256.Sum256([]byte(token))
	s.support.mu.Lock()
	grant, ok := s.support.active[hash]
	s.support.mu.Unlock()
	if !ok || !s.deps.Now().Before(grant.expires) || store != uuid.Nil && store != grant.store {
		return Access{}, ErrNoSession
	}
	trust, err := sqlc.New(s.deps.DB).GetHostSSOTrust(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Access{}, err
	}
	if trust.StoreID != grant.store || string(trust.PublicKey) != string(grant.key[:]) {
		s.support.mu.Lock()
		delete(s.support.active, hash)
		s.support.mu.Unlock()
		return Access{}, ErrNoSession
	}
	permissions := []string{"support.view", "team.access", "shop.read", "products.read", "orders.read", "customers.read", "discounts.read", "content.read", "files.read", "themes.read", "markets.read", "analytics.read", "resources.read", "definitions.read", "forms.read", "translations.read", "settings.read"}
	if grant.scope == "edit" {
		permissions = append(permissions, "support.edit", "products.write", "content.write", "files.write", "discounts.write", "markets.write", "translations.write", "orders.notes", "themes.edit", "shipping.write", "taxes.write")
	}
	return Access{SupportPreviews: grant.previews, StoreID: grant.store, Role: "support", SupportName: grant.name, SupportScope: grant.scope, Permissions: permissions}, nil
}

func (s *Service) endSupport(ctx context.Context, token string) error {
	hash := sha256.Sum256([]byte(token))
	s.support.mu.Lock()
	grant, ok := s.support.active[hash]
	delete(s.support.active, hash)
	s.support.mu.Unlock()
	if !ok {
		return nil
	}
	return sqlc.New(s.deps.DB).InsertAuditEvent(context.WithoutCancel(ctx), grant.event("account.support_sign_out"))
}

// SupportPreviews binds overlays to this one grant. Editor preview quotas
// bound the number of active sessions per store.
type SupportPreviews struct {
	ExpiresAt time.Time
	mu        sync.Mutex
	ids       [100]uuid.UUID
	next      int
}

func (p *SupportPreviews) Add(id uuid.UUID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ids[p.next] = id
	p.next = (p.next + 1) % len(p.ids)
}
func (p *SupportPreviews) Owns(id uuid.UUID) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return id != uuid.Nil && slices.Contains(p.ids[:], id)
}
