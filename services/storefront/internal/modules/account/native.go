package account

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"tabcommerce.io/domain/platformevents"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

// Native keeps customers and their sessions in the store's own database: a
// customer is a commerce.customers row, signed in with a code sent by email.
type Native struct {
	CustomerHook platformevents.CustomerHook
	DB           *pgxpool.Pool
	Key          *sealedbox.PrivateKey
	Now          func() time.Time
	Deliver      func(context.Context, CustomerScope, string, string, string) error
}

type nativeCall struct {
	customerHook platformevents.CustomerHook
	Credentials
	market string
	scope  CustomerScope
}

// For binds the credentials to one store.
func (n *Native) For(store uuid.UUID) (*nativeCall, error) {
	if n == nil || n.DB == nil || n.Key == nil || store == uuid.Nil {
		return nil, errAuthority
	}
	// The challenge pepper never leaves Storefront.
	key := sha256.Sum256([]byte("merqa/customer-credentials/v1\x00" + n.Key.Encode()))
	b := &nativeCall{customerHook: n.CustomerHook, scope: CustomerScope{Store: store, Source: nativesource.ID(store)}}
	b.Credentials = Credentials{DB: n.DB, Key: key[:], Now: n.Now, Lookup: b.lookup, Create: b.create, Deliver: n.Deliver, UpdateEmail: b.updateEmail}
	return b, nil
}

// Wishlist changes (or, with nothing to change, reads) the signed-in customer's saved products.
func (n *Native) Wishlist(ctx context.Context, store uuid.UUID, token string, add []int64, remove int64) (*storeapi.Wishlist, error) {
	b, err := n.For(store)
	if err != nil {
		return nil, err
	}
	return b.saved(ctx, token, add, remove)
}

// Session is the account state behind a customer cookie.
func (n *Native) Session(ctx context.Context, store uuid.UUID, token string) (State, error) {
	b, err := n.For(store)
	if err != nil {
		return State{}, err
	}
	return b.state(ctx, token)
}

func (n *Native) Logout(ctx context.Context, store uuid.UUID, token string) error {
	b, err := n.For(store)
	if err != nil {
		return err
	}
	return b.Logout(ctx, b.scope, token)
}

// Customer is the signed-in customer behind a cookie; no cookie is nobody, an ended one ErrSignedOut.
func (n *Native) Customer(ctx context.Context, store uuid.UUID, token string) (*storeapi.Customer, error) {
	if token == "" {
		return nil, nil
	}
	b, err := n.For(store)
	if err != nil {
		return nil, err
	}
	i, err := b.Resolve(ctx, b.scope, token)
	if err != nil {
		return nil, err
	}
	return &i.Profile, nil
}

func displayName(first, last, email string) string {
	if name := strings.TrimSpace(first + " " + last); name != "" {
		return name
	}
	name, _, _ := strings.Cut(email, "@")
	return name
}

func identityOf(id int64, email, first, last string) NativeIdentity {
	return NativeIdentity{ID: id, Email: email, AllowsRegistration: true,
		Profile: storeapi.Customer{ID: id, Email: email, FirstName: first, LastName: last, DisplayName: displayName(first, last, email)}}
}

// lookup reads the customer by bound id or by address; nobody is ID zero, and
// a new address follows the selected market’s account policy.
func (b *nativeCall) lookup(ctx context.Context, s CustomerScope, email string, id int64) (NativeIdentity, error) {
	q := sqlc.New(b.DB)
	if id > 0 {
		r, err := q.CustomerByID(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return NativeIdentity{}, nil
		}
		if err != nil {
			return NativeIdentity{}, err
		}
		return identityOf(r.ID, r.Email, r.FirstName, r.LastName), nil
	}
	r, err := q.CustomerByEmail(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) {
		allowed, err := q.AccountRegistrationEnabled(ctx, b.market)
		return NativeIdentity{AllowsRegistration: allowed}, err
	}
	if err != nil {
		return NativeIdentity{}, err
	}
	return identityOf(r.ID, r.Email, r.FirstName, r.LastName), nil
}

// emailTaken: customers_email_key refused the write.
func emailTaken(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "customers_email_key"
}

// create registers the address once: two first sign-ins of one address get the same customer. So does a
// sign-in that loses the address to a writer outside the lock: the second pass finds that customer.
func (b *nativeCall) create(ctx context.Context, s CustomerScope, email string) (NativeIdentity, error) {
	out, err := b.createOnce(ctx, s, email)
	if emailTaken(err) {
		return b.createOnce(ctx, s, email)
	}
	return out, err
}

func (b *nativeCall) createOnce(ctx context.Context, s CustomerScope, email string) (NativeIdentity, error) {
	var out NativeIdentity
	err := pgx.BeginFunc(ctx, b.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockStoreCustomers(ctx); err != nil {
			return err
		}
		r, err := q.CustomerByEmail(ctx, email)
		if err == nil {
			out = identityOf(r.ID, r.Email, r.FirstName, r.LastName)
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		allowed, err := q.AccountRegistrationEnabled(ctx, b.market)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrInvalidCode
		}
		id, err := q.CreateCustomer(ctx, email)
		if err != nil {
			return err
		}
		out = identityOf(id, email, "", "")
		return platformevents.PublishCustomers(ctx, tx, s.Store, "customer.created", b.customerHook, id)
	})
	return out, err
}

// updateEmail moves the customer to a free address; a changed old address or a taken new one is refused.
func (b *nativeCall) updateEmail(ctx context.Context, s CustomerScope, id int64, old, next string) error {
	return pgx.BeginFunc(ctx, b.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockStoreCustomers(ctx); err != nil {
			return err
		}
		r, err := q.CustomerByID(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && emailKey(r.Email) != emailKey(old) {
			return ErrInvalidEmail
		}
		if err != nil {
			return err
		}
		n, err := q.UpdateCustomerEmail(ctx, sqlc.UpdateCustomerEmailParams{ID: id, Email: next})
		// The query's own check reads a snapshot; a writer outside the lock (an import, a restore) can take the
		// address before this commits. customers_email_key then refuses it: the address is taken either way.
		if err == nil && n == 0 || emailTaken(err) {
			return ErrInvalidEmail
		}
		if err != nil {
			return err
		}
		return platformevents.PublishCustomers(ctx, tx, s.Store, "customer.updated", b.customerHook, id)
	})
}

func (b *nativeCall) state(ctx context.Context, token string) (State, error) {
	allowed, err := sqlc.New(b.DB).AccountRegistrationEnabled(ctx, b.market)
	if err != nil {
		return State{}, err
	}
	if token == "" {
		return State{CreatesAccounts: allowed}, nil
	}
	i, err := b.Resolve(ctx, b.scope, token)
	if errors.Is(err, ErrSignedOut) {
		return State{Ended: true, CreatesAccounts: allowed}, nil
	}
	if err != nil {
		return State{}, err
	}
	return State{Customer: &i.Profile, CreatesAccounts: allowed}, nil
}

func (b *nativeCall) signIn(ctx context.Context, email, code, ip string) (*storeapi.SignIn, error) {
	token, err := b.Exchange(ctx, b.scope, email, code, ip)
	if err != nil {
		return nil, err
	}
	i, err := b.Resolve(ctx, b.scope, token)
	if err != nil {
		return nil, err
	}
	return &storeapi.SignIn{Session: token, Expires: b.now().Add(14 * 24 * time.Hour).Unix(), Customer: i.Profile}, nil
}

func (b *nativeCall) saved(ctx context.Context, token string, add []int64, remove int64) (*storeapi.Wishlist, error) {
	ids, err := b.ChangeWishlist(ctx, b.scope, token, add, remove)
	if err != nil {
		return nil, err
	}
	return &storeapi.Wishlist{ProductIDs: ids, Full: len(ids) == 50}, nil
}

// fields are the customer's own fields the merchant made visible.
func (b *nativeCall) fields(ctx context.Context, customer int64) ([]storeapi.CustomerField, error) {
	raw, err := sqlc.New(b.DB).CustomerVisibleMetafields(ctx, customer)
	if err != nil {
		return nil, err
	}
	fields := []storeapi.CustomerField{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, errAuthority
	}
	return fields, nil
}
