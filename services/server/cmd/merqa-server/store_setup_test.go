package main

import (
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
)

func TestConfigureStoreChecksExpectedIdentityAndExitCodes(t *testing.T) {
	db := pgtest.PristinePool(t)
	id := uuid.NewString()
	t.Setenv("POSTGRES_DSN", db.Config().ConnString())
	t.Setenv("MERQA_STORE_ID", id)
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"--name", "uninitialized"}, 3},
		{[]string{"--id", uuid.NewString()}, 3},
		{[]string{"--id", id}, 0},
		{[]string{"--timezone", "nonsense"}, 2},
		{[]string{"--name", "Host shop"}, 0},
	} {
		if err := configureStore(t.Context(), tc.args); exitCode(err) != tc.code {
			t.Fatal(tc.args, err)
		}
	}
	t.Setenv("MERQA_STORE_ID", uuid.NewString())
	if err := configureStore(t.Context(), []string{"--name", "wrong database"}); exitCode(err) != 3 {
		t.Fatal(err)
	}
	var name string
	if err := db.QueryRow(t.Context(), "SELECT name FROM stores").Scan(&name); err != nil || name != "Host shop" {
		t.Fatal(name, err)
	}
}

// `store domain` on a provisioned shop: its exit statuses, in the order a control plane meets them.
func TestStoreDomainExitCodes(t *testing.T) {
	db := pgtest.PristinePool(t)
	id := uuid.NewString()
	t.Setenv("POSTGRES_DSN", db.Config().ConnString())
	t.Setenv("MERQA_STORE_ID", id)
	if err := configureStore(t.Context(), []string{"--id", id}); err != nil {
		t.Fatal(err)
	}
	if err := configureStore(t.Context(), []string{"--primary-domain", "shop.merqa.test"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"set-primary", "www.brand.test"}, 7},
		{[]string{"add", "www.brand.test"}, 0},
		{[]string{"set-primary", "www.brand.test"}, 0},
		{[]string{"set-primary", "www.brand.test"}, 0},
		{[]string{"remove", "www.brand.test"}, 8},
		{[]string{"set-primary"}, 2},
		{[]string{"set-primary", "not a host"}, 2},
		{[]string{"reset-primary"}, 0},
		{[]string{"remove", "www.brand.test"}, 0},
		{[]string{"list"}, 0},
	} {
		if err := storeDomain(t.Context(), tc.args); exitCode(err) != tc.code {
			t.Fatal(tc.args, err, exitCode(err))
		}
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO domains(host,kind,serves_market) VALUES('eu.brand.test','custom',true)`); err != nil {
		t.Fatal(err)
	}
	if err := storeDomain(t.Context(), []string{"remove", "eu.brand.test"}); exitCode(err) != 9 {
		t.Fatal(err)
	}
	if err := storeDomain(t.Context(), []string{"set-primary", "eu.brand.test"}); exitCode(err) != 9 {
		t.Fatal(err)
	}
	t.Setenv("MERQA_STORE_ID", uuid.NewString())
	if err := storeDomain(t.Context(), []string{"reset-primary"}); exitCode(err) != 3 {
		t.Fatal(err)
	}
}
