package storeexit

import (
	"bytes"
	"encoding/hex"
	"github.com/google/uuid"
	"strings"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"testing"
	"time"
)

func TestKlaviyoSettingsRoundTrip(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	target := pgtest.IsolatedPool(t)
	old, _ := sealedbox.GenerateKey()
	next, _ := sealedbox.GenerateKey()
	oldCipher, _ := old.Public().Seal([]byte("pk_roundtrip"))
	if _, err := db.Exec(ctx, "INSERT INTO klaviyo_settings(sealed_api_key,sealing_key_id,list_id,enabled,verified_at) VALUES($1,$2,'test',true,now())", oldCipher, hex.EncodeToString(old.Public().KeyID())); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	n, err := writeKlaviyo(ctx, sqlc.New(db), uuid.Nil, time.Time{}, &data)
	if err != nil || n != 1 || bytes.Contains(data.Bytes(), []byte("pk_roundtrip")) {
		t.Fatal("invalid encrypted export", err)
	}
	t.Setenv("SEALING_KEY", next.Encode())
	t.Setenv("SEALING_KEY_PREVIOUS", old.Encode())
	if err := restoreKlaviyo(ctx, exitrestore.New(target), uuid.Nil, time.Time{}, &data, n); err != nil {
		t.Fatal(err)
	}
	var ciphertext []byte
	var keyID, list string
	var enabled bool
	if err := target.QueryRow(ctx, "SELECT sealed_api_key,sealing_key_id,list_id,enabled FROM klaviyo_settings").Scan(&ciphertext, &keyID, &list, &enabled); err != nil {
		t.Fatal(err)
	}
	raw, err := next.Open(ciphertext)
	if err != nil || string(raw) != "pk_roundtrip" || bytes.Equal(oldCipher, ciphertext) || list != "test" || !enabled || keyID != hex.EncodeToString(next.Public().KeyID()) {
		t.Fatal("restore did not reseal or preserve settings", err)
	}
}

func TestMarketingSubscriptionsRestoreOnlyConfirmedIdentities(t *testing.T) {
	ctx := t.Context()
	source := pgtest.IsolatedPool(t)
	target := pgtest.IsolatedPool(t)
	_, err := source.Exec(ctx, `INSERT INTO marketing_subscriptions(email,confirmed_at,unsubscribe_digest,browser_digest) VALUES('shopper@example.test',now(),decode(repeat('11',32),'hex'),decode(repeat('22',32),'hex')),('pending@example.test',NULL,NULL,NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = target.Exec(ctx, "INSERT INTO commerce.customers(id,email) VALUES(3,'Shopper@example.test')")
	if err != nil {
		t.Fatal(err)
	}
	var member bytes.Buffer
	n, err := writeMarketingSubscriptions(ctx, sqlc.New(source), uuid.Nil, time.Time{}, &member)
	if err != nil || n != 1 || strings.Contains(member.String(), "pending@") || strings.Contains(member.String(), strings.Repeat("22", 32)) {
		t.Fatal("unsafe subscription export", err)
	}
	if err := restoreMarketingSubscriptions(ctx, exitrestore.New(target), uuid.Nil, time.Time{}, &member, n); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err = target.QueryRow(ctx, "SELECT customer_id=3 AND confirmed_at IS NOT NULL AND confirmation_digest IS NULL AND browser_digest IS NULL AND octet_length(unsubscribe_digest)=32 FROM marketing_subscriptions").Scan(&ok); err != nil || !ok {
		t.Fatal("restored subscription", err)
	}
}
