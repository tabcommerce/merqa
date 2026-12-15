package accounts

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// Merqa Host sign-in (packages/contracts/host-sso.md): the control plane signs a short-lived
// ticket for the merchant and their browser posts it here. The engine never calls the control
// plane; it only checks the ticket against the public key `store init` stored.
const (
	// HostTicketLifetime is the longest a ticket may say it lives (exp - iat).
	HostTicketLifetime = 60 * time.Second
	// HostClockAllowance is how far the control plane's clock may differ from this one.
	HostClockAllowance = 30 * time.Second
	// HostTicketMaxBytes bounds a ticket before any of it is decoded.
	HostTicketMaxBytes = 2048
	// HostTicketIssuer is the one issuer accepted.
	HostTicketIssuer = "merqa-host"
	// HostSignInAction is the audit action of every signed ticket presented, entered or refused.
	HostSignInAction = "account.host_sign_in"
)

var (
	// ErrHostSSODisabled: no control plane key or no Admin origin. The route answers 404.
	ErrHostSSODisabled = errors.New("host sign-in is not configured")
	// ErrHostTicket is every refusal. The reason goes to the audit log and the process log,
	// never to the browser.
	ErrHostTicket = errors.New("host sign-in refused")
	// ErrHostKey: the configured key is not a 32-byte Ed25519 public key in base64.
	ErrHostKey = errors.New("the Host SSO public key must be a 32-byte Ed25519 public key in base64")
	// ErrHostOwner: the store already belongs to another account.
	ErrHostOwner = errors.New("this store already has an owner with a different email")
	// ErrHostEmail: the owner email is not an email address.
	ErrHostEmail = errors.New("the owner email is not an email address")
)

var (
	hostTicketID = regexp.MustCompile(`^[A-Za-z0-9_-]{22,64}$`)
	hostEmail    = regexp.MustCompile(`^[^@\s]+@[^@\s]+$`)
)

// hostTicket is a ticket's payload.
type hostTicket struct {
	Role    string `json:"role"`
	Scope   string `json:"scope"`
	Act     string `json:"act"`
	V       int    `json:"v"`
	Iss     string `json:"iss"`
	Aud     string `json:"aud"`
	Sub     string `json:"sub"`
	StoreID string `json:"store_id"`
	Iat     int64  `json:"iat"`
	Exp     int64  `json:"exp"`
	Jti     string `json:"jti"`
}

// AdminOrigin normalizes an origin to scheme://host[:port] in lower case, or "" when raw is not
// an http(s) origin. A ticket's audience is compared with this form exactly.
func AdminOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// ParseHostKey reads the control plane's public key: the 32 raw bytes in base64, in the standard
// or the URL alphabet, with or without padding.
func ParseHostKey(encoded string) (ed25519.PublicKey, error) {
	encoded = strings.TrimRight(strings.TrimSpace(encoded), "=")
	for _, encoding := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if key, err := encoding.DecodeString(encoded); err == nil && len(key) == ed25519.PublicKeySize {
			return ed25519.PublicKey(key), nil
		}
	}
	return nil, ErrHostKey
}

// openHostTicket checks a ticket's signature and returns its payload. Nothing of an unsigned
// ticket is trusted, so every failure here is the same error.
func openHostTicket(key ed25519.PublicKey, token string) (hostTicket, error) {
	if len(token) > HostTicketMaxBytes {
		return hostTicket{}, errors.New("oversized ticket")
	}
	payload, signature, ok := strings.Cut(token, ".")
	if !ok || payload == "" {
		return hostTicket{}, errors.New("malformed ticket")
	}
	// Strict decoding: a second spelling of the same signature must not verify.
	sig, err := base64.RawURLEncoding.Strict().DecodeString(signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return hostTicket{}, errors.New("malformed signature")
	}
	if !ed25519.Verify(key, []byte(payload), sig) {
		return hostTicket{}, errors.New("signature does not verify")
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(payload)
	if err != nil {
		return hostTicket{}, errors.New("malformed payload")
	}
	var ticket hostTicket
	if err := json.Unmarshal(raw, &ticket); err != nil {
		return hostTicket{}, errors.New("malformed payload")
	}
	return ticket, nil
}

// refusal names the first claim of a signed ticket that this store does not accept, or "".
func (t hostTicket) refusal(origin string, store uuid.UUID, now time.Time) string {
	iat, exp := time.Unix(t.Iat, 0), time.Unix(t.Exp, 0)
	id, err := uuid.Parse(t.StoreID)
	switch {
	case t.V != 1:
		return "The ticket from Merqa Host has a version this store does not read."
	case t.Iss != HostTicketIssuer:
		return "The ticket was not issued by Merqa Host."
	case t.Aud != origin:
		return "The ticket from Merqa Host was issued for another Admin address."
	case err != nil || id != store:
		return "The ticket from Merqa Host was issued for another store."
	case !hostTicketID.MatchString(t.Jti):
		return "The ticket from Merqa Host has no usable id."
	case t.Sub == "" || t.Sub != NormalizeEmail(t.Sub) || !hostEmail.MatchString(t.Sub):
		return "The ticket from Merqa Host names no account."
	case !t.validPrincipal():
		return "The ticket from Merqa Host has an invalid support grant."
	case !exp.After(iat) || exp.Sub(iat) > HostTicketLifetime:
		return "The ticket from Merqa Host has an invalid lifetime."
	case iat.After(now.Add(HostClockAllowance)):
		return "The ticket from Merqa Host is dated in the future."
	case now.After(exp.Add(HostClockAllowance)):
		return "The ticket from Merqa Host had expired."
	}
	return ""
}

// HostSignInConfigured reports whether the instance names its Admin origin. Without one no
// ticket's audience can be checked, and the route answers 404 without asking the database.
func (s *Service) HostSignInConfigured() bool { return AdminOrigin(s.deps.AdminOrigin) != "" }

// EnterFromHost exchanges a ticket for a merchant or support session. A ticket
// works once: its id is recorded in the transaction that starts the session, so of two requests
// presenting it at the same moment one gets the session. A ticket that names no account that may
// enter is spent all the same.
func (s *Service) EnterFromHost(ctx context.Context, token string) (Session, error) {
	origin := AdminOrigin(s.deps.AdminOrigin)
	if origin == "" {
		return Session{}, ErrHostSSODisabled
	}
	trust, err := sqlc.New(s.deps.DB).GetHostSSOTrust(ctx)
	// The table's check keeps the key at 32 bytes; ed25519.Verify panics on any other length.
	if errors.Is(err, pgx.ErrNoRows) || err == nil && len(trust.PublicKey) != ed25519.PublicKeySize {
		return Session{}, ErrHostSSODisabled
	}
	if err != nil {
		return Session{}, err
	}
	ticket, err := openHostTicket(ed25519.PublicKey(trust.PublicKey), token)
	if err != nil {
		// Anyone can send this; it writes no row.
		s.logger().Warn("host sign-in refused", "reason", err.Error())
		return Session{}, ErrHostTicket
	}
	now := s.deps.Now()
	if reason := ticket.refusal(origin, trust.StoreID, now); reason != "" {
		s.hostRefused(ctx, sqlc.New(s.deps.DB), ticket, reason)
		return Session{}, ErrHostTicket
	}

	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return Session{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	used, err := q.UseHostSSOTicket(ctx, sqlc.UseHostSSOTicketParams{Jti: ticket.Jti, ExpiresAt: time.Unix(ticket.Exp, 0).Add(HostClockAllowance)})
	if err != nil {
		return Session{}, err
	}
	if used == 0 {
		// Give the connection back before the audit row takes one.
		_ = tx.Rollback(context.WithoutCancel(ctx))
		s.hostRefused(ctx, sqlc.New(s.deps.DB), ticket, "The ticket from Merqa Host was already used.")
		return Session{}, ErrHostTicket
	}
	if ticket.Role == "support" {
		return s.startSupport(ctx, tx, trust, ticket, now)
	}
	account, err := q.HostSSOAccount(ctx, ticket.Sub)
	reason := ""
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		reason = "The ticket from Merqa Host names an account this store does not have."
	case err != nil:
		return Session{}, err
	case !account.Owner && !account.Unclaimed:
		reason = "The ticket from Merqa Host names an account that is not the store's owner."
	case !account.Verified && s.requireVerified():
		reason = "The ticket from Merqa Host names an account whose email is not verified."
	}
	if reason != "" {
		s.hostRefused(ctx, q, ticket, reason)
		if err := tx.Commit(ctx); err != nil {
			return Session{}, err
		}
		return Session{}, ErrHostTicket
	}
	if err := q.DeleteExpiredSessions(ctx, account.ID); err != nil {
		return Session{}, err
	}
	session, err := s.startSessionWith(ctx, q, account.ID)
	if err != nil {
		return Session{}, err
	}
	if err := q.InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{
		UserID: pgtype.UUID{Bytes: account.ID, Valid: true},
		Action: HostSignInAction, ResourceType: "host_ticket", ResourceID: ticket.Jti,
		Changes: []byte(`{"v":2}`), Outcome: "succeeded",
	}); err != nil {
		return Session{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Session{}, err
	}
	return session, nil
}

// hostRefused records a signed ticket this store refused. The ticket came from the control plane,
// so the owner should see it; the row carries the ticket's id and the reason, not the address.
func (s *Service) hostRefused(ctx context.Context, q *sqlc.Queries, ticket hostTicket, reason string) {
	id := ticket.Jti
	if !hostTicketID.MatchString(id) {
		id = ""
	}
	err := q.InsertAuditEvent(context.WithoutCancel(ctx), sqlc.InsertAuditEventParams{
		Action: HostSignInAction, ResourceType: "host_ticket", ResourceID: id,
		Changes: []byte(`{"v":2}`), Outcome: "failed", Error: pgtype.Text{String: reason, Valid: true},
	})
	if err != nil {
		s.logger().Error("audit event not recorded", "action", HostSignInAction, "error", err)
	}
	s.logger().Warn("host sign-in refused", "reason", reason, "ticket", id)
}

func (s *Service) logger() *slog.Logger {
	if s.deps.Logger != nil {
		return s.deps.Logger
	}
	return slog.Default()
}

// HostProvision is what the control plane sets with `store init`: nil leaves a setting alone.
type HostProvision struct {
	// OwnerEmail is the merchant's address. The account is created without a password and with
	// the address verified; it claims the store on its first visit to the Admin.
	OwnerEmail *string
	// PublicKey is the control plane's Ed25519 public key in base64; "" removes it and turns
	// Host sign-in off.
	PublicKey *string
}

// Check validates the settings without a database.
func (p HostProvision) Check() error {
	if p.PublicKey != nil && strings.TrimSpace(*p.PublicKey) != "" {
		if _, err := ParseHostKey(*p.PublicKey); err != nil {
			return err
		}
	}
	if p.OwnerEmail != nil {
		if email := NormalizeEmail(*p.OwnerEmail); email == SupportSubject || len(email) > 254 || !hostEmail.MatchString(email) {
			return ErrHostEmail
		}
	}
	return nil
}

// ProvisionHost applies the settings in one transaction, serialized with the first sign-up, and
// names what changed and what already was as asked (owner_email, host_sso_public_key). Running
// it again changes nothing.
func ProvisionHost(ctx context.Context, db *pgxpool.Pool, p HostProvision) (changed, unchanged []string, err error) {
	if err = p.Check(); err != nil {
		return nil, nil, err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	if err = q.LockAccountSetup(ctx); err != nil {
		return nil, nil, err
	}
	note := func(name string, rows int64) {
		if rows > 0 {
			changed = append(changed, name)
		} else {
			unchanged = append(unchanged, name)
		}
	}
	if p.OwnerEmail != nil {
		email := NormalizeEmail(*p.OwnerEmail)
		owner, err := q.HostOwnerEmail(ctx)
		if err != nil {
			return nil, nil, err
		}
		if owner != "" && owner != email {
			return nil, nil, ErrHostOwner
		}
		name, _, _ := strings.Cut(email, "@")
		if len([]rune(name)) > 100 {
			name = string([]rune(name)[:100])
		}
		rows, err := q.CreateHostAccount(ctx, sqlc.CreateHostAccountParams{Email: email, Name: name})
		if err != nil {
			return nil, nil, err
		}
		note("owner_email", rows)
	}
	if p.PublicKey != nil {
		var rows int64
		if strings.TrimSpace(*p.PublicKey) == "" {
			rows, err = q.DeleteHostSSOKey(ctx)
		} else {
			key, _ := ParseHostKey(*p.PublicKey)
			rows, err = q.PutHostSSOKey(ctx, key)
		}
		if err != nil {
			return nil, nil, err
		}
		note("host_sso_public_key", rows)
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return changed, unchanged, nil
}
