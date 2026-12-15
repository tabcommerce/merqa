package account

import (
	"context"
	"errors"
	"testing"
	"time"
)

// uncommitted holds a customer row with the address in an open transaction that did not take the
// customers lock (an import or a restore writes that way), runs the call until it waits on that row,
// then commits the row.
func uncommitted(t *testing.T, c *center, email string, call func() error) (int64, error) {
	t.Helper()
	ctx := t.Context()
	tx, err := c.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var id int64
	if err := tx.QueryRow(ctx, `INSERT INTO commerce.customers(email) VALUES ($1) RETURNING id`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- call() }()
	deadline := time.Now().Add(10 * time.Second)
	for waiting := false; !waiting; {
		select {
		case err := <-done:
			t.Fatalf("the call did not wait for the open transaction: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("the call never reached the customers table")
		}
		if err := c.DB.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity
 WHERE datname = current_database() AND wait_event_type = 'Lock' AND wait_event = 'transactionid')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return id, <-done
}

// customers_email_key holds every writer to one customer per address. Storefront's own writers queue on
// one lock, so only a writer outside it can take an address mid-call: the caller then gets the answer it
// would have got a moment later, not a database error.
func TestAnAddressTakenDuringTheCallIsAnsweredNotFailed(t *testing.T) {
	c := newCenter(t)
	b, err := c.native.For(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	b.market = "us"
	ada := c.Customer("ada@example.test")

	_, err = uncommitted(t, c, "Taken@Example.test", func() error {
		return b.updateEmail(context.Background(), b.scope, ada, "ada@example.test", "taken@example.test")
	})
	if !errors.Is(err, ErrInvalidEmail) {
		t.Fatalf("moving to an address taken during the call: %v", err)
	}
	if n := c.Count(`SELECT count(*) FROM commerce.customers WHERE lower(email) = 'taken@example.test'`); n != 1 {
		t.Fatalf("%d customers hold the address", n)
	}
	if n := c.Count(`SELECT count(*) FROM commerce.customers WHERE id = $1 AND email = 'ada@example.test'`, ada); n != 1 {
		t.Fatal("the refused customer lost their address")
	}

	var got NativeIdentity
	first, err := uncommitted(t, c, "New@Example.test", func() error {
		var err error
		got, err = b.create(context.Background(), b.scope, "new@example.test")
		return err
	})
	if err != nil || got.ID != first {
		t.Fatalf("a first sign-in that lost the address got customer %d, want the one who holds it (%d): %v", got.ID, first, err)
	}
	if n := c.Count(`SELECT count(*) FROM commerce.customers WHERE lower(email) = 'new@example.test'`); n != 1 {
		t.Fatalf("%d customers hold the address", n)
	}

	// The index itself, for any writer: same address in another case, and no claim on a blank one.
	var pg interface{ SQLState() string }
	if _, err := c.DB.Exec(t.Context(), `INSERT INTO commerce.customers(email) VALUES ('ADA@EXAMPLE.TEST')`); !errors.As(err, &pg) || pg.SQLState() != "23505" {
		t.Fatalf("a second customer with the address in another case: %v", err)
	}
	c.Exec(`INSERT INTO commerce.customers(email) VALUES (''), (''), (NULL), (NULL)`)
}
