package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// The leases a point-in-time copy of a database carries: held by the process serving back then.
func copiedLease(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	if _, err := db.Exec(t.Context(), `INSERT INTO runtime_lease(slot,holder,fence,expires_at)
 VALUES('web','0b0e4d2e-4a53-4b8f-9b0a-2f6d1c1e7a01',7,clock_timestamp()+interval '2 minutes')
 ON CONFLICT (slot) DO UPDATE SET holder=EXCLUDED.holder, fence=EXCLUDED.fence, expires_at=EXCLUDED.expires_at`); err != nil {
		t.Fatal(err)
	}
}

func heldLeases(t *testing.T, db *pgxpool.Pool) (n int) {
	t.Helper()
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM runtime_lease WHERE expires_at>clock_timestamp()`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestReleaseLeaseExitCodes(t *testing.T) {
	db := pgtest.PristinePool(t)
	id := pgtest.Store(t, db)
	t.Setenv("POSTGRES_DSN", db.Config().ConnString())
	t.Setenv("MERQA_LEASE_DIR", "")
	var out bytes.Buffer
	leaseOut = &out
	t.Cleanup(func() { leaseOut = os.Stdout })
	run := func(args ...string) (int, map[string]any) {
		t.Helper()
		out.Reset()
		err := releaseLease(t.Context(), args)
		var said map[string]any
		if err == nil {
			if err := json.Unmarshal(out.Bytes(), &said); err != nil {
				t.Fatalf("output %q: %v", out.String(), err)
			}
		}
		return exitCode(err), said
	}

	t.Setenv("MERQA_STORE_ID", "")
	if code, _ := run(); code != 2 {
		t.Fatalf("no store id: %d", code)
	}
	t.Setenv("MERQA_STORE_ID", uuid.NewString())
	if code, _ := run(); code != 3 {
		t.Fatalf("another store's id: %d", code)
	}
	t.Setenv("MERQA_STORE_ID", id.String())
	if code, _ := run("--force"); code != 2 {
		t.Fatalf("unknown flag: %d", code)
	}
	if code, said := run(); code != 0 || said["changed"] != false || len(said["released"].([]any)) != 0 {
		t.Fatalf("nothing held: %d %v", code, said)
	}

	copiedLease(t, db)
	if code, _ := run(); code != statusLeaseHeld || heldLeases(t, db) != 1 {
		t.Fatalf("unproven: %d", code)
	}
	// A connected runtime session refuses the release whatever the operator states.
	cfg := db.Config().ConnConfig.Copy()
	cfg.RuntimeParams["application_name"] = "merqa:web:7"
	runtime, err := pgx.ConnectConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := run(); code != statusInstanceRunning || heldLeases(t, db) != 1 {
		t.Fatalf("running instance: %d", code)
	}
	_ = runtime.Close(context.Background())

	if code, _ := run("--confirm-stopped"); code != 2 || heldLeases(t, db) != 1 {
		t.Fatalf("caller assertion bypassed stop proof: %d", code)
	}

}

// `store restore` has no lease to release: a target that carries one is not empty, and the
// restore refuses it before writing anything. Leases arrive with a physical copy of a database,
// which is what `store release-lease` is for.
func TestRestoreRefusesATargetCarryingALease(t *testing.T) {
	commands := map[string]func(context.Context, []string) error{}
	registerStoreArchive(commands)
	src, dst := pgtest.PristinePool(t), pgtest.PristinePool(t)
	id := pgtest.Store(t, src)
	path := filepath.Join(t.TempDir(), "store.zip")
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", key.Encode())
	t.Setenv("MERQA_STORE_ID", id.String())
	t.Setenv("POSTGRES_DSN", src.Config().ConnString())
	if err := commands["export"](t.Context(), []string{"--out", path}); err != nil {
		t.Fatal(err)
	}
	copiedLease(t, dst)
	t.Setenv("POSTGRES_DSN", dst.Config().ConnString())
	if err := commands["restore"](t.Context(), []string{"--in", path}); archiveStatus(err) != 4 {
		t.Fatalf("restore into a target with a lease: %v", err)
	}
	if heldLeases(t, dst) != 1 {
		t.Fatal("a refused restore touched the lease")
	}
}
