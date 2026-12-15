package bootstrap

import (
	"bytes"
	"testing"
)

// dropCodeInjection is the version of the drop_code_injection migration.
const dropCodeInjection = 26

// Storefront code injection is gone: the upgrade drops the table, whatever it
// held, together with its CDN purge trigger.
func TestUpgradeDropsCodeInjection(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, dropCodeInjection-1))
	up(t)
	run(t, db, `INSERT INTO public.storefront_code_injection(head_html,body_end_html,updated_by) VALUES ('<script>x()</script>','<b>f</b>',gen_random_uuid())`)

	t.Setenv("MIGRATIONS_DIR", through(t, dir, dropCodeInjection))
	up(t)
	holds(t, db, "the code injection table is gone", `SELECT to_regclass('public.storefront_code_injection') IS NULL`)
	holds(t, db, "no trigger names it", `SELECT NOT EXISTS (SELECT 1 FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid WHERE c.relname='storefront_code_injection')`)
}

func TestDowngradeRestoresTheSchemaBeforeDroppingCodeInjection(t *testing.T) {
	old, dir, oldDSN := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, dropCodeInjection-1))
	up(t)
	want := schemaDump(t, oldDSN)
	old.Close()

	_, dir, dsn := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, dropCodeInjection))
	up(t)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	if got := schemaDump(t, dsn); !bytes.Equal(want, got) {
		t.Fatalf("schema after down differs from the previous release (%d and %d bytes)", len(want), len(got))
	}
}
