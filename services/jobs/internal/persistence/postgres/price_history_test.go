package postgres_test

import (
	"crypto/sha256"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

func TestPriceHistoryWriterCannotReviseOrRedirect(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	origin := sha256.Sum256([]byte("native:" + store.String()))
	basis := sha256.Sum256([]byte("included"))
	role := roletest.Committed(t, db, jobsRoleFile, "history_writer_")
	q := sqlc.New(role)
	stamp := func(n int) pgtype.Timestamptz {
		return pgtype.Timestamptz{Time: time.Date(2020, 1, n, 0, 0, 0, 0, time.UTC), Valid: true}
	}
	a := sqlc.RecordPublicPriceIntervalParams{StoreID: store, ExpectedSource: origin[:], TaxBasis: basis[:], ConcreteID: 8, Market: "home", Currency: "USD", Scale: 2, UnitMinor: 1150, StartsAt: stamp(1), EndsAt: stamp(2)}
	if n, err := q.RecordPublicPriceInterval(ctx, a); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	a.UnitMinor = 2000
	if _, err := q.RecordPublicPriceInterval(ctx, a); err == nil {
		t.Fatal("rewrote proven interval")
	}
	if _, err := role.Exec(ctx, `UPDATE commerce.price_intervals SET unit_minor=123`); err == nil {
		t.Fatal("writer altered old price")
	}
	other := pgtest.Store(t, pgtest.PristinePool(t))
	a.StoreID = other
	a.StartsAt = stamp(2)
	a.EndsAt = stamp(3)
	if n, err := q.RecordPublicPriceInterval(ctx, a); err != nil || n != 0 {
		t.Fatal("recorded for retired source", n, err)
	}
}
