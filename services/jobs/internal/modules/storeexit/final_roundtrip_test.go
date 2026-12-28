package storeexit

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestKlaviyoSameKeyRetainsMemberDigest(t *testing.T) {
	ctx := t.Context()
	src, dst := pgtest.PristinePool(t), pgtest.PristinePool(t)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", key.Encode())
	t.Setenv("SEALING_KEY_PREVIOUS", "")
	cipher, err := key.Public().Seal([]byte("private"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = src.Exec(ctx, "INSERT INTO klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES($1,'test',true,now())", cipher); err != nil {
		t.Fatal(err)
	}
	var first, again bytes.Buffer
	n, err := writeKlaviyo(ctx, sqlc.New(src), uuid.Nil, time.Time{}, &first)
	if err != nil {
		t.Fatal(err)
	}
	if err = restoreKlaviyo(ctx, exitrestore.New(dst), uuid.Nil, time.Time{}, bytes.NewReader(first.Bytes()), n); err != nil {
		t.Fatal(err)
	}
	_, err = writeKlaviyo(ctx, sqlc.New(dst), uuid.Nil, time.Time{}, &again)
	if err != nil || !bytes.Equal(first.Bytes(), again.Bytes()) {
		t.Fatalf("restored member digest changed: %v", err)
	}
}

func TestExportRestoreExportIsStable(t *testing.T) {
	src, dst := pgtest.PristinePool(t), pgtest.PristinePool(t)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", key.Encode())
	t.Setenv("PAYMENTS_SEALING_KEY", "")
	data, err := ExportEnvironment("same-job", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithExportMetadata(WithInstance(t.Context()), data)
	id := pgtest.Store(t, src)
	if _, err = src.Exec(ctx, `INSERT INTO store_markets(markets) VALUES('[]');
 INSERT INTO shipping_options(market_id,position,enabled,title,rates) VALUES('primary',1,true,'Standard','[]');
 INSERT INTO commerce.payment_outbox(event_id,topic,business_key,body,state) SELECT gen_random_uuid(),'order.paid','finished:'||n,'{}','done' FROM generate_series(1,513) n;
 ALTER SEQUENCE public.shipping_options_id_seq RESTART WITH 500`); err != nil {
		t.Fatal(err)
	}
	read := privateReviewDir(t.TempDir())
	source, err := WriteBundle(ctx, src, id, t.TempDir(), read)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(source.Directory, "manifest.json"))
	var manifest struct {
		Dispatch string `json:"payment_dispatch_sha256"`
	}
	if err != nil || json.Unmarshal(raw, &manifest) != nil || len(manifest.Dispatch) != 64 || manifest.Dispatch == digest(nil) {
		t.Fatal("missing snapshot dispatch evidence", err)
	}
	dest := filepath.Join(t.TempDir(), "objects")
	if err = RestoreBundle(WithRestoreKeys(ctx, key, key.Public()), dst, id, source, dest); err != nil {
		t.Fatal(err)
	}
	replayed, err := ReexportRestoredBundle(ctx, dst, id, t.TempDir(), source, dest)
	if err != nil {
		t.Fatal(err)
	}
	if source.ManifestSHA256 != replayed.ManifestSHA256 {
		t.Fatal("different manifest")
	}
	var v int
	if err = dst.QueryRow(ctx, `SELECT nextval('public.shipping_options_id_seq')`).Scan(&v); err != nil || v != 500 {
		t.Fatalf("restored sequence=%d, error=%v", v, err)
	}
}
