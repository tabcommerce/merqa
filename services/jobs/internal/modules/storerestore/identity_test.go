package storerestore_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/modules/storeexit"
	"tabcommerce.io/jobs/storearchive"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/storeidentity"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

func creationKey(t *testing.T, db *pgxpool.Pool) string {
	t.Helper()
	ctx := t.Context()
	id, err := storeidentity.Load(ctx, db, "")
	if err != nil {
		t.Fatal(err)
	}
	var a payments.Attempt
	a.Store = id.String()
	if err = db.QueryRow(ctx, `SELECT source,provider,mode,merchant,connection_generation,checkout_id,quote_revision,attempt_id FROM commerce.checkout_attempts`).Scan(&a.Source, &a.Provider, &a.Mode, &a.Account, &a.Generation, &a.Checkout, &a.Revision, &a.Number); err != nil {
		t.Fatal(err)
	}
	a.Amount = payments.Money{Minor: 1088, Currency: "USD"}
	var got string
	transport := roundTrip(func(req *http.Request) (*http.Response, error) {
		code := 200
		body := `{"object":"account","id":"acct_shop"}`
		if req.Method == "POST" {
			got = req.Header.Get("Idempotency-Key")
			code = 503
			body = "unavailable"
		}
		return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})
	adapter, err := payments.NewStripeRestricted(ctx, a.Merchant, "rk_test_fixture", transport)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = adapter.Create(ctx, a, "cmd-1")
	if got == "" {
		t.Fatal("adapter did not send a key")
	}
	return got
}
func TestKeepIdentityPreservesPaymentIdempotencyKeys(t *testing.T) {
	f := sourceFixture(t)
	if _, err := f.db.Exec(t.Context(), `INSERT INTO commerce.orders(id,checkout_id,order_state,funds_state) VALUES(3,'61000000-0000-4000-8000-000000000022','pending','unpaid'); INSERT INTO commerce.checkout_attempts(checkout_id,quote_revision,attempt_id,source,generation,frozen_quote,inventory_identity,cart_change_id,abandon_at,provider,mode,merchant,connection_generation) VALUES('61000000-0000-4000-8000-000000000022',1,1,'native',1,'{"currency":"USD"}','{"revision":7}',gen_random_uuid(),now(),'stripe','test','acct_shop',1)`); err != nil {
		t.Fatal(err)
	}
	before := creationKey(t, f.db)
	if before != "110864c689c6940976c2c8a055a065a29657bbb2df43f4272f302fe051f7206e" {
		t.Fatal("unexpected source Stripe idempotency key", before)
	}
	f.export(t)
	dst := pgtest.PristinePool(t)
	if err := f.restore(t.Context(), dst); err != nil {
		t.Fatal(err)
	}
	if after := creationKey(t, dst); before != after {
		t.Fatalf("idempotency key before=%s after=%s", before, after)
	}
}
func TestNewIdentityIsolatesObjectsAndResetsGrants(t *testing.T) {
	f := sourceFixture(t)
	ctx := t.Context()
	user := uuid.New()
	oldHook, err := f.key.Public().Seal([]byte("hook-config"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.Exec(ctx, "INSERT INTO users(id,email,name,password_hash) VALUES($1,'owner@example.test','Owner','test-hash')", user); err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.Exec(ctx, `INSERT INTO application_installations(id,creator_id,name,topics,desired_state,revision,created_at,updated_at,config) VALUES(gen_random_uuid(),$1,'Hook',ARRAY['orders/create'],'active',1,now(),now(),$2)`, user, oldHook); err != nil {
		t.Fatal(err)
	}
	// Both instances share a storage root, as they do with one hosted bucket.
	root := t.TempDir()
	t.Setenv("ASSETS_DIR", root)
	body := []byte("private library fixture")
	sum := sha256.Sum256(body)
	item := storeexit.MediaFile{Key: fmt.Sprintf("media/%s/%x/file.pdf", f.id, sum), Size: int64(len(body)), SHA256: fmt.Sprintf("%x", sum), MIME: "application/pdf"}
	file := filepath.Join(root, item.Key)
	if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, body, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.Exec(ctx, "INSERT INTO commerce.media_files(id,filename,storage_key,mime_type,size_bytes,sha256) VALUES(82,'file.pdf',$1,$2,$3,$4)", item.Key, item.MIME, item.Size, sum[:]); err != nil {
		t.Fatal(err)
	}
	f.export(t)
	dst := pgtest.PristinePool(t)
	id := uuid.New()
	if err = storearchive.Restore(context.Background(), dst, id.String(), f.archive, f.key, f.key, nil, nil, true); err != nil {
		t.Fatal(err)
	}
	var safe bool
	if err = dst.QueryRow(ctx, `SELECT EXISTS(SELECT FROM public.store_identity WHERE store_id=$1) AND
 EXISTS(SELECT FROM public.application_installations WHERE desired_state='removed' AND config IS NULL)
 AND EXISTS(SELECT FROM public.store_restore_state WHERE quarantined AND (report->>'requires_reauthorization')::boolean)`, id).Scan(&safe); err != nil || !safe {
		t.Fatal("new identity retained source authority", err)
	}
	if err = storearchive.Open(ctx, dst, id.String(), false); err != nil {
		t.Fatal(err)
	}
	destination, err := storeexit.OpenLibrary(ctx, dst, id, f.key)
	if err != nil {
		t.Fatal(err)
	}
	source, err := storeexit.OpenLibrary(ctx, f.db, f.id, f.key)
	if err != nil {
		t.Fatal(err)
	}
	newItem := item
	newItem.Key = strings.Replace(item.Key, f.id.String(), id.String(), 1)
	for _, scope := range []struct {
		lib        storeexit.Library
		id         uuid.UUID
		own, other storeexit.MediaFile
	}{
		{source, f.id, item, newItem}, {destination, id, newItem, item},
	} {
		if err := scope.lib.CopyVerified(ctx, scope.id, scope.own, io.Discard); err != nil {
			t.Fatal(err)
		}
		if err := scope.lib.CopyVerified(ctx, scope.id, scope.other, io.Discard); !errors.Is(err, storeexit.ErrInvalidBundle) {
			t.Fatal("cross-identity object read", err)
		}
	}
}

func TestRestoreInvitationsByIdentity(t *testing.T) {
	f := sourceFixture(t)
	ctx := t.Context()
	_, err := f.db.Exec(ctx, `
WITH author AS (
 INSERT INTO public.users(email,name,password_hash) VALUES ('owner@example.test','Owner','test-hash') RETURNING id
)
INSERT INTO public.team_invitations(email,role,token_hash,expires_at,created_by,accepted_by,accepted_at,revoked_at)
SELECT state || '@example.test','staff',sha256(convert_to(state,'UTF8')),timestamptz '2050-01-01',author.id,
 CASE WHEN state='accepted' THEN author.id END,
 CASE WHEN state='accepted' THEN timestamptz '2026-01-01' END,
 CASE WHEN state='revoked' THEN timestamptz '2026-01-02' END
FROM author CROSS JOIN (VALUES ('pending'),('accepted'),('revoked')) AS invitations(state)`)
	if err != nil {
		t.Fatal(err)
	}
	f.export(t)
	for _, mode := range []string{"keep", "new"} {
		t.Run(mode, func(t *testing.T) {
			id := f.id
			if mode == "new" {
				id = uuid.New()
			}
			target := pgtest.PristinePool(t)
			if err := storearchive.Restore(ctx, target, id.String(), f.archive, f.key, f.key, nil, nil, mode == "new"); err != nil {
				t.Fatal(err)
			}
			var intact bool
			err := target.QueryRow(ctx, `SELECT count(*)=3 AND bool_and(
 token_hash=sha256(convert_to(split_part(email,'@',1),'UTF8')) AND expires_at=timestamptz '2050-01-01'
 AND CASE email
   WHEN 'pending@example.test' THEN accepted_at IS NULL AND (revoked_at IS NOT NULL)=$1
   WHEN 'accepted@example.test' THEN accepted_at=timestamptz '2026-01-01' AND revoked_at IS NULL
   WHEN 'revoked@example.test' THEN revoked_at=timestamptz '2026-01-02'
   ELSE false END IS TRUE)
 FROM public.team_invitations`, mode == "new").Scan(&intact)
			if err != nil || !intact {
				t.Fatalf("restored invitations do not match %s identity policy: %v", mode, err)
			}
		})
	}
}
