package sites

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestServicePause(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := context.Background()
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind) VALUES('billing.test','custom'),('alias.test','platform')`); err != nil {
		t.Fatal(err)
	}
	full := New(Deps{DB: db, IncludeServicePauses: true})
	oss := New(Deps{DB: db})
	if _, err := db.Exec(ctx, `UPDATE stores SET billing_paused=true WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"billing.test", "alias.test"} {
		if _, err := full.Host(ctx, host); !errors.Is(err, ErrUnknownHost) {
			t.Fatalf("paused origin %s %v", host, err)
		}
		if _, err := oss.Host(ctx, host); err != nil {
			t.Fatalf("OSS inherited paid pause %v", err)
		}
	}
	if _, err := db.Exec(ctx, `UPDATE stores SET billing_paused=false,edge_paused=true WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := full.Host(ctx, "billing.test"); !errors.Is(err, ErrUnknownHost) {
		t.Fatal("manual withdrawal bypassed", err)
	}
}

func TestBillingPausedPreview(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	ctx := t.Context()
	hash := sha256.Sum256([]byte("preview-token"))
	_, err := db.Exec(ctx, `WITH theme AS (INSERT INTO themes(name,role) VALUES('preview','unpublished') RETURNING id)
 INSERT INTO preview_sessions(theme_id,token_hash,kind,expires_at) SELECT id,$1,'editor',now()+interval '1 hour' FROM theme`, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	cloud := New(Deps{DB: db, IncludeServicePauses: true})
	for _, paused := range []bool{false, true, false} {
		if _, err = db.Exec(ctx, `UPDATE stores SET billing_paused=$1 WHERE singleton`, paused); err != nil {
			t.Fatal(err)
		}
		preview, err := cloud.Preview(ctx, "preview-token")
		if paused && !errors.Is(err, ErrPreviewExpired) || !paused && (err != nil || preview.StoreID != id) {
			t.Fatalf("paused=%v, preview=%v err=%v", paused, preview.StoreID, err)
		}
	}
}
