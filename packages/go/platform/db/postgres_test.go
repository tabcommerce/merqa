package platformdb

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPoolConfigSetsSizeAndTimeouts(t *testing.T) {
	env := map[string]string{}
	cfg, err := PoolConfigFromEnv("postgres://u@127.0.0.1:5432/db", func(k string) string { return env[k] }, 16, 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	pc, err := cfg.pgx()
	if err != nil {
		t.Fatal(err)
	}
	params := pc.ConnConfig.RuntimeParams
	if pc.MaxConns != 16 || params["statement_timeout"] != "15000" || params["lock_timeout"] != "10000" || params["idle_in_transaction_session_timeout"] != "60000" {
		t.Fatalf("defaults: max %d params %v", pc.MaxConns, params)
	}
	env = map[string]string{"POSTGRES_MAX_CONNS": "40", "POSTGRES_STATEMENT_TIMEOUT": "2m", "POSTGRES_LOCK_TIMEOUT": "3s", "POSTGRES_IDLE_IN_TRANSACTION_TIMEOUT": "0"}
	if cfg, err = PoolConfigFromEnv("postgres://u@127.0.0.1:5432/db", func(k string) string { return env[k] }, 16, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	if pc, err = cfg.pgx(); err != nil {
		t.Fatal(err)
	}
	params = pc.ConnConfig.RuntimeParams
	if pc.MaxConns != 40 || params["statement_timeout"] != "120000" || params["lock_timeout"] != "3000" || params["idle_in_transaction_session_timeout"] != "" {
		t.Fatalf("configured: max %d params %v", pc.MaxConns, params)
	}
	for _, bad := range []map[string]string{{"POSTGRES_MAX_CONNS": "0"}, {"POSTGRES_MAX_CONNS": "x"}, {"POSTGRES_STATEMENT_TIMEOUT": "soon"}, {"POSTGRES_LOCK_TIMEOUT": "-1s"}} {
		env = bad
		if _, err := PoolConfigFromEnv("postgres://u@127.0.0.1:5432/db", func(k string) string { return env[k] }, 16, 15*time.Second); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	// A DSN that sets a timeout itself keeps it.
	if cfg, err = PoolConfigFromEnv("postgres://u@127.0.0.1:5432/db?statement_timeout=5000", func(string) string { return "" }, 16, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	if pc, err = cfg.pgx(); err != nil || pc.ConnConfig.RuntimeParams["statement_timeout"] != "5000" {
		t.Fatalf("DSN timeout overridden: %v %v", pc.ConnConfig.RuntimeParams, err)
	}
}

// R2-2: a plan estimated above jit_above_cost was compiled before it ran, 0.9 s on every product save.
// The store's sessions run without JIT unless the DSN asks for it.
func TestPoolSessionsRunWithoutJIT(t *testing.T) {
	for dsn, want := range map[string]string{
		"postgres://u@127.0.0.1:5432/db":        "off",
		"postgres://u@127.0.0.1:5432/db?jit=on": "on",
	} {
		cfg, err := PoolConfigFromEnv(dsn, func(string) string { return "" }, 16, 15*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		pc, err := cfg.pgx()
		if err != nil || pc.ConnConfig.RuntimeParams["jit"] != want {
			t.Fatalf("%s: jit %q, want %q (%v)", dsn, pc.ConnConfig.RuntimeParams["jit"], want, err)
		}
		payments, err := pgxpool.ParseConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := ConfigurePayments(payments, 2); err != nil || payments.ConnConfig.RuntimeParams["jit"] != want {
			t.Fatalf("payments %s: jit %q, want %q (%v)", dsn, payments.ConnConfig.RuntimeParams["jit"], want, err)
		}
	}
}
