package reviews

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// R1: a review invitation is not needed to complete the purchase, so a complaint stops it like an
// unsubscribe: nothing is sent and the receipt is terminal.
func TestInvitationSkipsAComplainedAddress(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	key, _ := sealedbox.GenerateKey()
	sealed, _ := key.Public().Seal([]byte(strings.Repeat("k", 32)))
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := db.Exec(ctx, `INSERT INTO review_settings(admin_key,storefront_key,enabled,enabled_at) VALUES ($1, $1, true, $2)`, sealed, now.Add(-20*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind) VALUES ('review.example.test', 'platform')`); err != nil {
		t.Fatal(err)
	}
	seedInvitation(t, db, store, purchaseAt(now.Add(-8*24*time.Hour), false))
	if _, err := db.Exec(ctx, `INSERT INTO email_suppressions(address,reason) VALUES ('buyer@example.test','complained')`); err != nil {
		t.Fatal(err)
	}
	sent := 0
	s := &Service{DB: db, Key: key, Now: func() time.Time { return now }, Scheme: "https"}
	s.sendMail = func(context.Context, uuid.UUID, string, string, model.Mail) (string, error) {
		sent++
		return "accepted", nil
	}
	for range 2 {
		if err := s.Run(ctx, store); err != nil {
			t.Fatal(err)
		}
	}
	var states []string
	rows, err := db.Query(ctx, `SELECT state FROM review_deliveries`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var state string
		_ = rows.Scan(&state)
		states = append(states, state)
	}
	if sent != 0 || len(states) != 1 || states[0] != "suppressed" {
		t.Fatalf("an invitation went to a complained address: sent=%d states=%v", sent, states)
	}
}
