package stores

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
)

var (
	// ErrErasureNotFound answers a read of a request that is not this store's, or by a caller who is not its owner now.
	ErrErasureNotFound = errors.New("privacy erasure not found")
	// ErrErasureSubject means the request names no usable subject.
	ErrErasureSubject = errors.New("an erasure needs a valid email address, a customer ID, or both")
	// ErrErasureBusy means the store already has too many open requests.
	ErrErasureBusy = errors.New("too many erasure requests are still open")
)

// Erasures is the owner's side of durable personal data erasure: it records a
// request and reads its progress. Jobs alone erases, and alone decides when
// the request is complete. The caller supplies the store and user from the
// authenticated session only.
type Erasures struct {
	DB *pgxpool.Pool
}

// Erasure is one request as its owner sees it. State is pending, erasing
// (rows are being erased), purging (rows are gone; private objects that held
// a copy are being deleted) or completed. A completed request no longer names
// its subject.
type Erasure struct {
	ID          uuid.UUID
	State       string
	Email       string
	CustomerID  int64
	RequestedAt time.Time
	// ErasedAt is when the last matching row was erased; CompletedAt when the
	// last private copy was confirmed deleted.
	ErasedAt, CompletedAt *time.Time
	// Retrying is true while the last attempt failed and Jobs is backing off.
	Retrying bool
}

func erasureView(id uuid.UUID, state, email string, customer int64, requested time.Time, scanned, completed pgtype.Timestamptz, attempts int32) Erasure {
	e := Erasure{ID: id, State: state, Email: email, CustomerID: customer, RequestedAt: requested, Retrying: attempts > 0}
	if state == "reviews" || state == "accounts" {
		e.State = "erasing"
	}
	if scanned.Valid {
		e.ErasedAt = &scanned.Time
	}
	if completed.Valid {
		e.CompletedAt = &completed.Time
	}
	return e
}

// Request records an erasure of one data subject of the store: by email, by
// customer ID of the store's currently verified Woo site, or both. Asking
// again while that subject's erasure is open returns the open request.
func (s Erasures) Request(ctx context.Context, store, owner uuid.UUID, email string, customer int64) (Erasure, error) {
	if store == uuid.Nil || owner == uuid.Nil {
		return Erasure{}, errors.New("erasure request needs its authenticated store and owner")
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if email != "" {
		if parsed, err := mail.ParseAddress(email); err != nil || parsed.Address != email || len(email) > 254 {
			return Erasure{}, ErrErasureSubject
		}
	}
	if customer < 0 || (email == "" && customer == 0) {
		return Erasure{}, ErrErasureSubject
	}
	var id uuid.UUID
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		// Before anything about the store is read: a non-owner learns nothing, not even whether it is connected.
		if owns, err := q.PrivacyOwner(ctx, owner); err != nil || !owns {
			return errors.Join(err, ErrErasureNotFound)
		}
		params := sqlc.RequestPrivacyErasureParams{OwnerID: owner, Email: email}
		if customer > 0 {
			// A customer ID names a customer of this store: the source is the one Storefront writes the
			// customer's account binding, sessions and sign-in codes under, so Jobs deletes exactly those.
			params.CustomerSourceID, params.CustomerID = pgtype.UUID{Bytes: nativesource.ID(store), Valid: true}, pgtype.Int8{Int64: customer, Valid: true}
		}
		var err error
		if id, err = q.RequestPrivacyErasure(ctx, params); !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		// An open request for this subject, too many open requests, or ownership lost since the check above.
		id, err = q.OpenPrivacyErasure(ctx, sqlc.OpenPrivacyErasureParams{Email: email, CustomerSourceID: params.CustomerSourceID, CustomerID: params.CustomerID})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Erasure{}, ErrErasureBusy
	}
	if err != nil {
		return Erasure{}, err
	}
	// Get repeats the owner check.
	return s.Get(ctx, store, owner, id)
}

// Get reads one request of the store for one of its current owners.
func (s Erasures) Get(ctx context.Context, store, owner, id uuid.UUID) (Erasure, error) {
	row, err := sqlc.New(s.DB).PrivacyErasure(ctx, sqlc.PrivacyErasureParams{ID: id, OwnerID: owner})
	if errors.Is(err, pgx.ErrNoRows) {
		return Erasure{}, ErrErasureNotFound
	}
	if err != nil {
		return Erasure{}, err
	}
	return erasureView(row.ID, row.State, row.Email, row.CustomerID, row.RequestedAt, row.ScannedAt, row.CompletedAt, row.Attempts), nil
}

// List reads the store's latest 50 requests, newest first. A caller who is
// not an owner now gets ErrErasureNotFound, not an empty list.
func (s Erasures) List(ctx context.Context, store, owner uuid.UUID) ([]Erasure, error) {
	q := sqlc.New(s.DB)
	rows, err := q.PrivacyErasures(ctx, owner)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		if owns, err := q.PrivacyOwner(ctx, owner); err != nil || !owns {
			return nil, errors.Join(err, ErrErasureNotFound)
		}
	}
	out := make([]Erasure, 0, len(rows))
	for _, row := range rows {
		out = append(out, erasureView(row.ID, row.State, row.Email, row.CustomerID, row.RequestedAt, row.ScannedAt, row.CompletedAt, row.Attempts))
	}
	return out, nil
}
