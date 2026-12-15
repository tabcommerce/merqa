package storerestore_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/jobs/storearchive"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestRestoreReSealsAllCredentialFamilies(t *testing.T) {
	ctx := t.Context()
	src := pgtest.PristinePool(t)
	id := pgtest.Store(t, src)
	key := func() *sealedbox.PrivateKey {
		k, e := sealedbox.GenerateKey()
		if e != nil {
			t.Fatal(e)
		}
		return k
	}
	source, payment, next, nextPayment := key(), key(), key(), key()
	seal := func(k *sealedbox.PrivateKey, v string) []byte {
		box, e := k.Public().Seal([]byte(v))
		if e != nil {
			t.Fatal(e)
		}
		return box
	}
	add := func(sql string, args ...any) {
		if _, e := src.Exec(ctx, sql, args...); e != nil {
			t.Fatal(e)
		}
	}
	tag := fmt.Sprintf("%x", source.Public().KeyID())
	add("INSERT INTO notification_settings(sealed_config) VALUES($1)", seal(source, "smtp"))
	add("INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed) VALUES('stripe','test',1,'native','merchant',$1)", seal(payment, "stripe"))
	add("INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,ended) VALUES('paypal','test',2,'native','merchant','owner_revoked')")
	add("INSERT INTO klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES($1,$2,true,now())", seal(source, "klaviyo"), tag)
	add(`INSERT INTO shipping_provider_connections VALUES('shippo',$1,$2,now(),'{"mode":"test"}')`, seal(source, "shippo"), tag)
	add(`INSERT INTO media_storage_settings(revision,backend,endpoint,region,bucket,public_base_url,path_style,sealed_credentials,sealing_key_id,state)
 VALUES(gen_random_uuid(),'s3','https://s3.example','auto','media','https://cdn.example',true,$1,$2,'active')`, seal(source, `["access","secret"]`), tag)
	front := key()
	t.Setenv("STOREFRONT_SEALING_PUBLIC_KEY", source.Public().Encode())
	add("INSERT INTO review_settings(admin_key,storefront_key) VALUES($1,$2)", seal(source, "review-signing"), seal(source, "review-signing"))
	user := uuid.New()
	add("INSERT INTO users(id,email,name,password_hash) VALUES($1,'owner@example.test','Owner','test-hash')", user)
	add("INSERT INTO memberships(user_id,role) VALUES($1,'owner')", user)
	hooks := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	for _, id := range hooks {
		add(`INSERT INTO application_installations(id,creator_id,name,topics,desired_state,revision,created_at,updated_at,config)
 VALUES($1,$2,'Hook',ARRAY['orders/create'],'active',1,now(),now(),$3)`, id, user, seal(source, id.String()))
	}
	dir := t.TempDir()
	archive := filepath.Join(dir, "instance.zip")
	t.Setenv("SEALING_KEY", source.Encode())
	t.Setenv("PAYMENTS_SEALING_KEY", "")
	if err := storearchive.Export(ctx, src, id.String(), archive, "keys", "", []byte(source.Encode())); err == nil {
		t.Fatal("export without payment recipient succeeded")
	}
	t.Setenv("PAYMENTS_SEALING_KEY", payment.Encode())

	if err := storearchive.Export(ctx, src, id.String(), archive, "keys", "", []byte(source.Encode())); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", next.Encode())
	t.Setenv("STOREFRONT_SEALING_PUBLIC_KEY", front.Public().Encode())
	t.Setenv("PAYMENTS_SEALING_KEY", nextPayment.Encode())
	for _, mode := range []string{"keep", "new"} {
		t.Run(mode, func(t *testing.T) {
			db := pgtest.PristinePool(t)
			targetID := id
			fresh := mode == "new"
			if fresh {
				targetID = uuid.New()
			}
			restore := func(oldPayment *sealedbox.PrivateKey) error {
				return storearchive.Restore(ctx, db, targetID.String(), archive, source, next, oldPayment, nextPayment, fresh)
			}
			if err := restore(nil); !errors.Is(err, storearchive.ErrCorrupt) {
				t.Fatalf("missing previous payment key: %v", err)
			}
			var untouched bool
			if err := db.QueryRow(ctx, "SELECT NOT EXISTS(SELECT FROM public.store_identity) AND NOT EXISTS(SELECT FROM public.users)").Scan(&untouched); err != nil || !untouched {
				t.Fatal("failed restore mutated target", err)
			}
			if err := restore(payment); err != nil {
				t.Fatal(err)
			}
			checks := []struct {
				table, field, plain string
				k                   *sealedbox.PrivateKey
			}{
				{"review_settings", "admin_key", "review-signing", next}, {"review_settings", "storefront_key", "review-signing", front}, {"notification_settings", "sealed_config", "smtp", next}, {"klaviyo_settings", "sealed_api_key", "klaviyo", next}, {"shipping_provider_connections", "sealed_credentials", "shippo", next}, {"media_storage_settings", "sealed_credentials", `["access","secret"]`, next},
			}
			if mode == "keep" {
				checks = append(checks, struct {
					table, field, plain string
					k                   *sealedbox.PrivateKey
				}{"commerce.payment_grants", "sealed", "stripe", nextPayment})
			}
			for _, check := range checks {
				var box []byte
				if err := db.QueryRow(ctx, "SELECT "+check.field+" FROM "+check.table+" WHERE "+check.field+" IS NOT NULL").Scan(&box); err != nil {
					t.Fatal(err)
				}
				plain, err := check.k.Open(box)
				if err != nil || string(plain) != check.plain {
					t.Fatalf("%s not usable with new key", check.table)
				}
			}
			if mode == "keep" {
				for _, hook := range hooks {
					var box []byte
					if err := db.QueryRow(ctx, "SELECT config FROM application_installations WHERE id=$1", hook).Scan(&box); err != nil {
						t.Fatal(err)
					}
					plain, err := next.Open(box)
					if err != nil || string(plain) != hook.String() {
						t.Fatal("batch assigned webhook ciphertext to the wrong record", err)
					}
				}
			}
			var grants int
			if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.payment_grants WHERE ended IS NULL").Scan(&grants); err != nil || (grants == 1) != (mode == "keep") {
				t.Fatalf("active grants=%d %v", grants, err)
			}
			var preserved bool
			if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM commerce.payment_grants WHERE ended='owner_revoked' AND sealed IS NULL)
 AND EXISTS(SELECT FROM memberships m JOIN users u ON u.id=m.user_id WHERE m.user_id=$1 AND u.password_hash='test-hash')`, user).Scan(&preserved); err != nil || !preserved {
				t.Fatal("tombstone or user missing", err)
			}
		})
	}
}
