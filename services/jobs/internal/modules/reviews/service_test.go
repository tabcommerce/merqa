package reviews

import (
	"context"
	"github.com/google/uuid"
	"strings"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/reviewtoken"
	"tabcommerce.io/platform/sealedbox"
	"testing"
	"time"
)

func TestInvitationDeliveryRecovery(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	other := pgtest.PristinePool(t)
	key, _ := sealedbox.GenerateKey()
	raw := []byte(strings.Repeat("k", 32))
	sealed, _ := key.Public().Seal(raw)
	now := time.Now().UTC().Truncate(time.Second)
	_, err := db.Exec(ctx, `INSERT INTO review_settings(admin_key,storefront_key,enabled,enabled_at) VALUES ($1, $1, true, $2)`, sealed, now.Add(-20*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO domains(host,kind) VALUES ('review.example.test', 'platform')`)
	if err != nil {
		t.Fatal(err)
	}
	sent := 0
	attempts := 0
	keySeen := ""
	seedInvitation(t, db, store, purchaseAt(now.Add(-8*24*time.Hour), false))
	s := &Service{DB: db, Key: key, Now: func() time.Time { return now }, Scheme: "https"}
	s.sendMail = func(_ context.Context, _ uuid.UUID, _, _ string, m model.Mail) (string, error) {
		attempts++
		if keySeen == "" {
			keySeen = m.Key
			sent++
		} else if keySeen != m.Key {
			t.Fatal("retry changed delivery key")
		}
		token := strings.Split(m.URL, "#token=")[1]
		claims, err := reviewtoken.Verify(raw, token, store.String(), now)
		if err != nil || claims.Order != 42 {
			t.Errorf("invitation grant: %+v %v", claims, err)
		}
		if attempts == 1 {
			return "retry", email.ErrTemporary
		}
		return "accepted", nil
	}
	target := store
	if err = s.Run(ctx, target); err == nil {
		t.Fatal("lost reply reported success")
	}
	if err = s.Run(ctx, target); err != nil {
		t.Fatal(err)
	}
	if err = s.Run(ctx, target); err != nil {
		t.Fatal(err)
	}
	if sent != 1 || attempts != 2 {
		t.Fatalf("duplicate delivery: sends=%d attempts=%d", sent, attempts)
	}
	rows, err := sqlc.New(other).ReviewDeliveryStates(ctx, []string{keySeen})
	if err != nil || len(rows) != 0 {
		t.Fatal("cross-store receipt leak")
	}
	_, err = db.Exec(ctx, `UPDATE review_deliveries SET state='unknown'`)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Run(ctx, target); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Fatal("unknown outcome blindly resent")
	}
	_, err = db.Exec(ctx, `UPDATE review_deliveries SET state='retry',updated_at=now()-interval '8 days'`)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Run(ctx, target); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Fatal("expired retry sent another mail")
	}

}
