package main

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestRedriveQuarantinedFact(t *testing.T) {
	db := pgtest.Pool(t)
	t.Setenv("POSTGRES_DSN", db.Config().ConnString())
	store, event := pgtest.Store(t, db), uuid.New()
	var digest string
	err := db.QueryRow(t.Context(), `INSERT INTO commerce.payment_outbox(event_id,topic,business_key,body,state,due_at) VALUES($1,'order.paid',$1::uuid::text,$2,'quarantined',now()+interval '1 day') RETURNING digest`, event, []byte("original fact")).Scan(&digest)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec(context.Background(), `DELETE FROM commerce.payment_outbox WHERE event_id=$1`, event); err != nil {
			t.Error(err)
		}
	})
	for _, wrong := range [][]string{{uuid.NewString(), event.String(), digest}, {store.String(), uuid.NewString(), digest}, {store.String(), event.String(), strings.Repeat("0", 64)}} {
		if run(t.Context(), wrong) == nil {
			t.Fatal("another reference was accepted")
		}
	}
	ref := []string{store.String(), event.String(), digest}
	cmd := exec.CommandContext(t.Context(), "go", append([]string{"run", "-trimpath", "."}, ref...)...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("redrive process: %v: %s", err, output)
	}
	if run(t.Context(), ref) == nil {
		t.Fatal("repeated command reported a second transition")
	}
	var ready bool
	if err := db.QueryRow(t.Context(), `SELECT state='ready' AND due_at<=now() AND digest=$2 AND job_id IS NULL FROM commerce.payment_outbox WHERE event_id=$1`, event, digest).Scan(&ready); err != nil || !ready {
		t.Fatal("original fact was not made due for normal dispatch", err)
	}
}
