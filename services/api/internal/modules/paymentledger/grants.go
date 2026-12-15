package paymentledger

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/sealedbox"
)

// A renewable credential is exchanged this long before it runs out.
const renewalMargin = 5 * time.Minute

type Grants struct {
	DB  *pgxpool.Pool
	Key *sealedbox.PrivateKey
	// Renew exchanges a renewable grant's credential with its provider and
	// returns the credential's lifetime. Only ErrUnauthorized ends the grant.
	Renew func(context.Context, payments.Grant) (payments.Grant, time.Duration, error)
}

// A grant has no local end date: it lasts until the owner revokes it or the
// provider refuses it.
type grantEnvelope struct {
	Grant payments.Grant
	// Fresh is when a renewable Grant.Credential runs out; zero when it does not.
	Fresh time.Time
}

// storedGrant is one read: the opened envelope, the ciphertext it came from
// (the version a renewal replaces) and PG time at that read.
type storedGrant struct {
	grantEnvelope
	sealed []byte
	readAt time.Time
}

func (g Grants) grantBinding(ctx context.Context, m payments.Merchant) (ledgerdb.LoadOriginalGrantParams, error) {
	store, err := uuid.Parse(m.Store)
	if err != nil || store == uuid.Nil || store.String() != m.Store {
		return ledgerdb.LoadOriginalGrantParams{}, payments.ErrUnauthorized
	}
	if err := verifyIdentity(ctx, g.DB, store, payments.ErrUnauthorized); err != nil {
		return ledgerdb.LoadOriginalGrantParams{}, err
	}
	return ledgerdb.LoadOriginalGrantParams{Provider: m.Provider, Mode: m.Mode, Generation: m.Generation, Source: m.Source, Merchant: m.Account}, nil
}

// claimEnrollment reserves a generation without granting any authority. Even
// an interrupted exchange leaves the row behind so no replica can replay it.
func (g Grants) claimEnrollment(ctx context.Context, m payments.Merchant) error {
	b, err := g.grantBinding(ctx, m)
	if err != nil {
		return err
	}
	n, err := ledgerdb.New(g.DB).ClaimEnrollment(ctx, ledgerdb.ClaimEnrollmentParams(b))
	if err == nil && n == 0 {
		return ErrAdminDenied
	}
	return err
}

// Save completes a claimed enrollment and cannot activate a revoked generation.
// fresh is when a renewable credential runs out and zero for any other grant.
func (g Grants) Save(ctx context.Context, grant payments.Grant, fresh time.Time) error {
	b, err := g.grantBinding(ctx, grant.Merchant)
	if err != nil {
		return err
	}
	if !grant.Valid() || (grant.Renewal != "") == fresh.IsZero() {
		return payments.ErrUnauthorized
	}
	e := grantEnvelope{Grant: grant}
	if !fresh.IsZero() {
		e.Fresh = fresh.UTC().Truncate(time.Microsecond)
	}
	sealed, err := g.seal(e)
	if err != nil {
		return err
	}
	n, err := ledgerdb.New(g.DB).StoreOriginalGrant(ctx, ledgerdb.StoreOriginalGrantParams{Provider: b.Provider, Mode: b.Mode, Generation: b.Generation, Source: b.Source, Merchant: b.Merchant, Sealed: sealed})
	if err != nil || n == 1 {
		return err
	}
	stored, err := g.load(ctx, grant.Merchant)
	if err != nil {
		return err
	}
	if stored.grantEnvelope != e {
		return payments.ErrUnauthorized
	}
	return nil
}

func (g Grants) seal(e grantEnvelope) ([]byte, error) {
	plain, err := json.Marshal(e)
	if err != nil {
		return nil, payments.ErrInvalid
	}
	return g.Key.Public().Seal(plain)
}

// load opens the stored envelope. It never contacts a provider.
func (g Grants) load(ctx context.Context, m payments.Merchant) (storedGrant, error) {
	b, err := g.grantBinding(ctx, m)
	if err != nil {
		return storedGrant{}, err
	}
	r, err := ledgerdb.New(g.DB).LoadOriginalGrant(ctx, b)
	if errors.Is(err, pgx.ErrNoRows) {
		return storedGrant{}, payments.ErrUnauthorized
	}
	if err != nil {
		return storedGrant{}, err
	}
	plain, err := g.Key.Open(r.Sealed)
	var e grantEnvelope
	if err != nil || json.Unmarshal(plain, &e) != nil || e.Grant.Merchant != m || !e.Grant.Valid() || (e.Grant.Renewal != "") == e.Fresh.IsZero() {
		return storedGrant{}, payments.ErrUnauthorized
	}
	return storedGrant{e, r.Sealed, r.ReadAt.Time.UTC()}, nil
}

// Load resolves the original grant, first exchanging a renewable credential
// that is about to run out.
func (g Grants) Load(ctx context.Context, m payments.Merchant) (payments.Grant, error) {
	s, err := g.load(ctx, m)
	if err != nil || s.Grant.Renewal == "" || s.Fresh.After(s.readAt.Add(renewalMargin)) {
		return s.Grant, err
	}
	return g.renew(ctx, m, s, s.Fresh.After(s.readAt))
}

// Renewed returns the grant's current credential after the provider rejected
// one. A credential that cannot be renewed stays rejected; only the provider
// refusing the renewal itself ends the grant.
func (g Grants) Renewed(ctx context.Context, m payments.Merchant, rejected string) (payments.Grant, error) {
	s, err := g.load(ctx, m)
	if err != nil {
		return payments.Grant{}, err
	}
	if s.Grant.Renewal == "" {
		return payments.Grant{}, payments.ErrUnauthorized
	}
	if s.Grant.Credential != rejected {
		return s.Grant, nil
	}
	return g.renew(ctx, m, s, false)
}

// renew exchanges the credential that was read. The lease commits first and no
// transaction is open during the provider request. usable says the credential
// read still works, so a caller that cannot renew right now keeps using it.
func (g Grants) renew(ctx context.Context, m payments.Merchant, s storedGrant, usable bool) (payments.Grant, error) {
	unchanged := func() (payments.Grant, error) {
		if usable {
			return s.Grant, nil
		}
		return payments.Grant{}, payments.ErrUnknown
	}
	b, err := g.grantBinding(ctx, m)
	if err != nil {
		return payments.Grant{}, err
	}
	if g.Renew == nil {
		return unchanged()
	}
	q := ledgerdb.New(g.DB)
	won, err := q.ClaimGrantRenewal(ctx, ledgerdb.ClaimGrantRenewalParams{Provider: b.Provider, Mode: b.Mode, Generation: b.Generation, Source: b.Source, Merchant: b.Merchant, Read: s.sealed})
	if err != nil {
		return payments.Grant{}, err
	}
	if won != 1 {
		// Another process holds the lease or already replaced the envelope.
		latest, err := g.load(ctx, m)
		if err != nil {
			return payments.Grant{}, err
		}
		if latest.Grant.Credential != s.Grant.Credential && latest.Fresh.After(latest.readAt) {
			return latest.Grant, nil
		}
		return unchanged()
	}
	next, ttl, err := g.Renew(ctx, s.Grant)
	// Record an observed provider answer even if the caller has gone.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if errors.Is(err, payments.ErrUnauthorized) {
		if _, err := q.EndRefusedGrant(save, ledgerdb.EndRefusedGrantParams{Provider: b.Provider, Mode: b.Mode, Generation: b.Generation, Source: b.Source, Merchant: b.Merchant, Read: s.sealed}); err != nil {
			return payments.Grant{}, err
		}
		return payments.Grant{}, payments.ErrUnauthorized
	}
	// Anything else proves nothing about the merchant. The lease runs out by itself.
	if err != nil || next.Merchant != m || next.Issuer != s.Grant.Issuer || next.VerifiedHost != s.Grant.VerifiedHost || next.Renewal == "" || !next.Valid() || ttl <= 0 {
		return unchanged()
	}
	// readAt precedes the exchange, so the token is not trusted past the provider's time.
	e := grantEnvelope{Grant: next, Fresh: s.readAt.Add(ttl)}
	sealed, err := g.seal(e)
	if err != nil {
		return payments.Grant{}, err
	}
	n, err := q.StoreRenewedGrant(save, ledgerdb.StoreRenewedGrantParams{Provider: b.Provider, Mode: b.Mode, Generation: b.Generation, Source: b.Source, Merchant: b.Merchant, Sealed: sealed, Read: s.sealed})
	if err != nil {
		return payments.Grant{}, err
	}
	if n != 1 {
		// Revoked or ended in between: the exchanged token is discarded with the grant.
		latest, err := g.load(save, m)
		return latest.Grant, err
	}
	return next, nil
}

// State reports whether the generation holds an authorization and, if it
// ended, why. It is a local read.
func (g Grants) State(ctx context.Context, m payments.Merchant) (active bool, ended string, err error) {
	if _, err = g.load(ctx, m); err == nil {
		return true, "", nil
	}
	if !errors.Is(err, payments.ErrUnauthorized) {
		return false, "", err
	}
	b, err := g.grantBinding(ctx, m)
	if errors.Is(err, payments.ErrUnauthorized) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	ended, err = ledgerdb.New(g.DB).OriginalGrantEnded(ctx, ledgerdb.OriginalGrantEndedParams(b))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", nil
	}
	return false, ended, err
}

// EndDeauthorized acts on a verified notice that a provider account left the
// platform application. confirm re-reads the provider outside any transaction;
// only its confirmation ends the generations this application issued for that
// account. Generations enrolled after the read
// started, or issued by another application, are not what was confirmed.
func (g Grants) EndDeauthorized(ctx context.Context, n ProviderNotice, issuer string, confirm func(context.Context) (bool, error)) error {
	if !n.Deauthorized || n.Account == "" || issuer == "" || confirm == nil {
		return payments.ErrUnknown
	}
	q := ledgerdb.New(g.DB)
	rows, err := q.MerchantGrants(ctx, ledgerdb.MerchantGrantsParams{Provider: n.Provider, Mode: n.Mode, Merchant: n.Account})
	if err != nil {
		return err
	}
	var read [][]byte
	for _, sealed := range rows {
		plain, err := g.Key.Open(sealed)
		var e grantEnvelope
		if err == nil && json.Unmarshal(plain, &e) == nil && e.Grant.Provider == n.Provider && e.Grant.Mode == n.Mode && e.Grant.Account == n.Account && e.Grant.Issuer == issuer {
			read = append(read, sealed)
		}
	}
	if len(read) == 0 {
		return nil
	}
	gone, err := confirm(ctx)
	if err != nil || !gone {
		return err
	}
	// Record the provider's answer even if the notice's sender has gone.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err = q.EndDeauthorizedGrants(save, ledgerdb.EndDeauthorizedGrantsParams{Provider: n.Provider, Mode: n.Mode, Merchant: n.Account, Read: read})
	return err
}

func (g Grants) Revoke(ctx context.Context, m payments.Merchant) error {
	b, err := g.grantBinding(ctx, m)
	if err != nil {
		return err
	}
	n, err := ledgerdb.New(g.DB).RevokeOriginalGrant(ctx, ledgerdb.RevokeOriginalGrantParams(b))
	if err == nil && n != 1 {
		return payments.ErrUnauthorized
	}
	return err
}
