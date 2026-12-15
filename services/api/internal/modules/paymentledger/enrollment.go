package paymentledger

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	"tabcommerce.io/platform/payments"
)

const EnrollmentPath = "/internal/admin/enrollment/"
const enrollmentAudience = "merqa-payments:owner-enrollment:"

type EnrollmentCommand struct {
	Store, Owner, Request                                      uuid.UUID
	Session, Source, Host, Provider, Mode, Account, Generation string
	State, Proof, CheckoutKey                                  string
	Consent                                                    bool
}

type enrollmentIntent struct {
	Audience string
	Issued   int64
	Command  EnrollmentCommand
}

type EnrollmentResult struct {
	CheckoutSelection string `json:"checkout_selection,omitempty" enum:"unselected,selected,disabled"`
	Source            string `json:"source"`
	Generation        string `json:"generation" pattern:"^[1-9][0-9]{0,18}$"`
	State             string `json:"state,omitempty"`
	AuthorizeURL      string `json:"authorize_url,omitempty"`
	PublicKey         string `json:"public_key,omitempty"`
	Active            bool   `json:"active"`
	Ended             string `json:"ended,omitempty" enum:"owner_revoked,provider_refused" doc:"Why this generation no longer holds an authorization. Its receipts accept only external refund records."`
}

type EnrollmentProvider interface {
	Start(context.Context, payments.Merchant, string, bool) (string, error)
	Verify(context.Context, payments.Merchant, string, string, string) (payments.Grant, time.Duration, error)
}

type ceremonyKey struct {
	store          uuid.UUID
	provider, mode string
}
type ceremony struct {
	owner, request                        uuid.UUID
	session, source, host, account, state string
	consent                               bool
	expires                               int64
}

type Enrollment struct {
	grants   Grants
	verify   ed25519.PublicKey
	provider func(string, string) EnrollmentProvider
	mu       sync.Mutex
	pending  map[ceremonyKey]ceremony
}

func NewEnrollment(g Grants, public ed25519.PublicKey, provider func(string, string) EnrollmentProvider) *Enrollment {
	return &Enrollment{grants: g, verify: public, provider: provider, pending: make(map[ceremonyKey]ceremony)}
}

// One local browser challenge per tenant/provider/mode. Only the PG claim
// arbitrates exchanges across replicas; only the saved grant conveys authority.
func (e *Enrollment) challenge(c EnrollmentCommand, now int64, start bool) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	k := ceremonyKey{c.Store, c.Provider, c.Mode}
	old, ok := e.pending[k]
	want := ceremony{owner: c.Owner, request: c.Request, session: c.Session, source: c.Source, host: c.Host, account: c.Account, consent: c.Consent, state: old.state, expires: old.expires}
	if start {
		if ok && old == want && old.expires > now {
			return old.state, nil
		}
		if len(e.pending) >= 4096 {
			maps.DeleteFunc(e.pending, func(_ ceremonyKey, v ceremony) bool { return v.expires <= now })
			if _, exists := e.pending[k]; !exists && len(e.pending) >= 4096 {
				return "", errAdminUnavailable
			}
		}
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		want.state = base64.RawURLEncoding.EncodeToString(raw)
		want.expires = now + 600
		e.pending[k] = want
		return want.state, nil
	}
	if !ok || old != want || old.state != c.State || old.expires <= now {
		return "", ErrAdminDenied
	}
	delete(e.pending, k)
	return old.state, nil
}

func (e *Enrollment) Signed(ctx context.Context, op string, body, sig []byte) (EnrollmentResult, error) {
	var v enrollmentIntent
	var out EnrollmentResult
	if len(e.verify) != ed25519.PublicKeySize || !ed25519.Verify(e.verify, body, sig) || json.Unmarshal(body, &v) != nil || v.Audience != enrollmentAudience+op {
		return out, ErrAdminDenied
	}
	c := v.Command
	session, err := hex.DecodeString(c.Session)
	source, se := hex.DecodeString(c.Source)
	if c.Store == uuid.Nil || c.Owner == uuid.Nil || err != nil || se != nil || len(source) != 32 || len(session) != 32 || c.Account == "" || len(c.Account) > 200 || (c.Mode != "test" && c.Mode != "live") {
		return out, ErrAdminDenied
	}
	if err := verifyIdentity(ctx, e.grants.DB, c.Store, ErrAdminDenied); err != nil {
		return out, err
	}
	now, err := ledgerdb.New(e.grants.DB).PaymentClock(ctx)
	if err != nil {
		return out, err
	}
	if v.Issued > now+signerClockLead || v.Issued <= now-60 {
		return out, ErrAdminDenied
	}
	// The caller keeps its request UUID, not a mutable "current connection".
	h := sha256.Sum256(c.Request[:])
	gen := int64(binary.BigEndian.Uint64(h[:8]) >> 1)
	if c.Generation != "" {
		switch op {
		case "activate", "disable", "status", "revoke":
			gen, err = strconv.ParseInt(c.Generation, 10, 64)
			if err != nil || c.Request != uuid.Nil {
				return out, ErrAdminDenied
			}
		default:
			return out, ErrAdminDenied
		}
	} else if c.Request == uuid.Nil {
		return out, ErrAdminDenied
	}
	if gen <= 0 {
		return out, ErrAdminDenied
	}
	m := payments.Merchant{Store: c.Store.String(), Provider: c.Provider, Mode: c.Mode, Source: c.Source, Generation: gen, Account: c.Account}
	out.Source, out.Generation = m.Source, strconv.FormatInt(m.Generation, 10)
	switch op {
	case "activate", "disable", "status":
		b, err := e.grants.grantBinding(ctx, m)
		if err != nil {
			return out, err
		}
		q := ledgerdb.New(e.grants.DB)
		if op != "status" {
			selection := "disabled"
			var publicKey string
			if op == "activate" {
				if c.Provider == "stripe" {
					publicKey = checkoutPublicKey(c.Mode, c.CheckoutKey)
					if !validCheckoutPublicKey(c.Mode, publicKey) {
						return out, ErrAdminDenied
					}
				} else if c.CheckoutKey != "" {
					return out, ErrAdminDenied
				}
				selection = "selected"
			}
			n, err := q.SetCheckoutGrantSelection(ctx, ledgerdb.SetCheckoutGrantSelectionParams{
				Provider: b.Provider, Mode: b.Mode, Generation: b.Generation,
				Source: b.Source, Merchant: b.Merchant, Selection: selection, PublicKey: publicKey,
			})
			// One selected generation per provider: a second selection is refused, not retried.
			var taken *pgconn.PgError
			if n != 1 && err == nil || errors.As(err, &taken) && taken.Code == "23505" {
				return out, ErrAdminDenied
			}
			if err != nil {
				return out, err
			}
		}
		out.Active, out.Ended, err = e.grants.State(ctx, m)
		if err == nil && (out.Active || out.Ended != "") {
			out.CheckoutSelection, err = q.ReadCheckoutGrantSelection(ctx, ledgerdb.ReadCheckoutGrantSelectionParams(b))
		}
		return out, err
	case "revoke":
		return out, e.grants.Revoke(ctx, m)
	case "start":
		used, err := ledgerdb.New(e.grants.DB).EnrollmentGenerationUsed(ctx, ledgerdb.EnrollmentGenerationUsedParams{Provider: m.Provider, Mode: m.Mode, Generation: gen})
		if err != nil {
			return out, err
		}
		if used {
			// A claimed generation is never reopened and never contacts the provider here.
			_, err := e.grants.load(ctx, m)
			out.Active = err == nil
			return out, err
		}
	case "finish", "cancel":
	default:
		return out, ErrAdminDenied
	}
	p := e.provider(m.Provider, m.Mode)
	if p == nil || c.Host == "" {
		return out, ErrAdminDenied
	}
	state, err := e.challenge(c, now, op == "start")
	if err != nil {
		return out, err
	}
	if op == "cancel" {
		return out, nil
	}
	if op == "start" {
		out.State = state
		out.AuthorizeURL, err = p.Start(ctx, m, state, c.Consent)
		if err == nil && out.AuthorizeURL == "" {
			out.PublicKey = e.grants.Key.Public().Encode()
		}
		return out, err
	}
	// The claim commits before Verify. Never release it on a provider error:
	// a rejected account read can follow a successful exchange, and a timeout
	// cannot prove the provider didn't consume the proof.
	if err := e.grants.claimEnrollment(ctx, m); err != nil {
		return out, err
	}
	grant, ttl, err := p.Verify(ctx, m, c.Host, state, c.Proof)
	if err != nil {
		return out, err
	}
	// ttl is how long a renewable credential works; a fixed grant has none.
	if grant.Merchant != m || (grant.Renewal != "") != (ttl > 0) {
		return out, payments.ErrUnauthorized
	}
	// Save an observed success even if the caller disconnected. Revocation can
	// still win the conditional write, and the receipt recovers a saved grant.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var fresh time.Time
	if ttl > 0 {
		fresh = time.Unix(now, 0).Add(ttl)
	}
	err = e.grants.Save(saveCtx, grant, fresh)
	out.Active = err == nil
	return out, err
}

func validCheckoutPublicKey(mode, key string) bool {
	prefix := "pk_" + mode + "_"
	if !strings.HasPrefix(key, prefix) || len(key) <= len(prefix) || len(key) > len(prefix)+240 {
		return false
	}
	for _, r := range key[len(prefix):] {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}
