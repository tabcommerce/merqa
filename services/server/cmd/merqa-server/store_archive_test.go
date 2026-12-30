package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/downloads"
	"tabcommerce.io/domain/support"
	"tabcommerce.io/jobs/storearchive"
	"tabcommerce.io/platform/exportzip"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/schemaversion"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/platform/storeidentity"
	"tabcommerce.io/platform/supportfiles"
)

func TestStoreArchiveRoundTrip(t *testing.T) {
	for _, version := range []int{2, 3} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) { roundTripArchive(t, version) })
	}
}

func roundTripArchive(t *testing.T, version int) {
	commands := map[string]func(context.Context, []string) error{}
	registerStoreArchive(commands)
	src, dst := pgtest.PristinePool(t), pgtest.PristinePool(t)
	id := pgtest.Store(t, src)
	if _, err := src.Exec(t.Context(), "INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(81,'Tea','tea','active','simple')"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASSETS_DIR", filepath.Join(t.TempDir(), "assets"))
	if exportzip.MaxSchema != schemaversion.Head || exportzip.MaxDownloadBytes != downloads.MaxBytes || exportzip.MaxSupportBytes != supportfiles.MaxBytes {
		t.Fatal("archive protocol limits need review")
	}
	t.Setenv("MERQA_MANAGED_MEDIA", "1")
	t.Setenv("MERQA_SUPPORT_STORAGE", "private-disk")
	t.Setenv("ENGINE_IMAGE", "example:1")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	thread, err := support.New(src, os.Getenv("ASSETS_DIR")).Send(t.Context(), uuid.NewString(), support.Command{IdempotencyKey: "receipt", Name: "receipt.png", Data: photo.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	attachment := thread.Messages[0].File.ID
	fileID := uuid.MustParse("ffffffff-ffff-4fff-8fff-ffffffffffff")
	payload := []byte{0, 255, 32, 92}
	sum := fmt.Sprintf("%x", sha256.Sum256(payload))
	if err := downloads.InstallObject(fileID, sum, 4, bytes.NewReader(payload)); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Exec(t.Context(), `INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES('ffffffff-ffff-4fff-8fff-ffffffffffff','a.pdf',4,encode(sha256(decode('00ff205c','hex')),'hex'));
 INSERT INTO commerce.digital_product_offers(product_id) VALUES(81);
 INSERT INTO commerce.digital_product_files(product_id,position,file_id) SELECT 81,1,id FROM commerce.digital_files;
 INSERT INTO commerce.orders(id,order_state,funds_state,paid_at) VALUES(901,'completed','paid',now());
 INSERT INTO commerce.order_lines(id,product_id,order_id,quantity) VALUES(902,81,901,1);
 INSERT INTO commerce.download_grants(line_id,file_id,used,max_downloads,lifetime_days) SELECT 902,id,1,2,7 FROM commerce.digital_files;
 INSERT INTO commerce.download_events(grant_id,file_id,kind,transferred) SELECT id,file_id,'sent',4 FROM commerce.download_grants;
 INSERT INTO commerce.order_lines(id,product_id,order_id,quantity) VALUES(903,81,901,1);
 INSERT INTO commerce.download_grants(line_id,file_id,revoked_at) SELECT 903,id,now() FROM commerce.digital_files`); err != nil {
		t.Fatal(err)
	}
	var active, revoked uuid.UUID
	var expires time.Time
	if err := src.QueryRow(t.Context(), `SELECT a.id, a.expires, b.id FROM commerce.download_access a, commerce.download_access b WHERE a.line_id=902 AND b.line_id=903`).Scan(&active, &expires, &revoked); err != nil {
		t.Fatal(err)
	}
	proof := []byte("%PDF-1.4\nShared proof\n%%EOF")
	uploaded, err := downloads.SaveAttachment(t.Context(), src, 901, "merchant", downloads.AttachmentChange{Action: "upload", Key: uuid.New(), Filename: "proof.pdf", Body: proof})
	if err != nil {
		t.Fatal(err)
	}
	shared, err := downloads.SaveAttachment(t.Context(), src, 901, "merchant", downloads.AttachmentChange{Action: "edit", Key: uuid.New(), ID: uploaded.ID, Expected: uploaded.Revision, Name: "Proof", Visible: true})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "store.zip")
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", key.Encode())
	t.Setenv("MERQA_STORE_ID", id.String())
	t.Setenv("POSTGRES_DSN", src.Config().ConnString())
	args := []string{"--out", path, "--job", "daily", "--slug", "example"}
	if version == 3 {
		args = append(args, "--format", "3")
	}
	if err := commands["export"](t.Context(), args); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASSETS_DIR", filepath.Join(t.TempDir(), "assets"))
	t.Setenv("POSTGRES_DSN", dst.Config().ConnString())
	verify := func(name string) error {
		z, err := zip.OpenReader(name)
		if err != nil {
			return err
		}
		defer z.Close()
		meta, _, err := exportzip.Verify(&z.Reader, []byte(key.Encode()), nil)
		if err == nil && (meta.Version != version || meta.Store != id.String() || meta.Job != "daily" || meta.Shop != "example" || meta.Image != "example:1") {
			t.Fatalf("source binding: %+v", meta)
		}
		return err
	}
	var verification bytes.Buffer
	archiveOut = &verification
	t.Cleanup(func() { archiveOut = os.Stdout })
	if err := commands["verify"](t.Context(), []string{"--in", path, "--format", fmt.Sprint(version)}); err != nil {
		t.Fatal(err)
	}
	var checked struct {
		exportzip.Metadata
		Digest string `json:"manifest_sha256"`
	}
	if err = json.Unmarshal(verification.Bytes(), &checked); err != nil || checked.Version != version || checked.Store != id.String() || checked.Job != "daily" || len(checked.Digest) != 64 {
		t.Fatalf("verification: %s %v", verification.String(), err)
	}
	if err := commands["verify"](t.Context(), []string{"--in", path, "--format", fmt.Sprint(5 - version)}); !errors.Is(err, storearchive.ErrCorrupt) {
		t.Fatalf("wrong archive version: %v", err)
	}
	if err := verify(path); err != nil {
		t.Fatal(err)
	}
	restore := func() error { return commands["restore"](t.Context(), []string{"--in", path}) }
	if err := commands["restore"](t.Context(), nil); !errors.Is(err, storeidentity.ErrArgument) {
		t.Fatalf("missing argument: %v", err)
	}
	wrongKey, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", wrongKey.Encode())
	if err := restore(); archiveStatus(err) != 5 {
		t.Fatalf("wrong key: %v", err)
	}
	t.Setenv("SEALING_KEY", key.Encode())
	damaged := filepath.Join(t.TempDir(), "changed-media.zip")
	corruptMediaPart(t, path, damaged)
	if err := verify(damaged); !errors.Is(err, exportzip.ErrCorrupt) {
		t.Fatalf("damaged ZIP: %v", err)
	}
	if err := commands["restore"](t.Context(), []string{"--in", damaged}); archiveStatus(err) != 5 {
		t.Fatalf("changed media: %v", err)
	}
	if _, err := dst.Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(82,'Coffee','coffee','active','simple')`); err != nil {
		t.Fatal(err)
	}
	if err := restore(); archiveStatus(err) != 4 {
		t.Fatalf("business rows in uninitialized target: %v", err)
	}
	if _, err := dst.Exec(t.Context(), `DELETE FROM commerce.products WHERE id=82`); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MERQA_STORE_ID", uuid.NewString())
	if err := restore(); !errors.Is(err, storeidentity.ErrIdentity) {
		t.Fatalf("wrong identity: %v", err)
	}
	t.Setenv("MERQA_STORE_ID", id.String())
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	var binary string
	if err := dst.QueryRow(t.Context(), `SELECT c.digest FROM commerce.digital_files c JOIN commerce.download_access a ON c.id=a.file_id JOIN commerce.digital_product_files d ON a.file_id=d.file_id JOIN commerce.download_events e ON e.grant_id=a.id WHERE a.available AND a.used=1 AND e.transferred=4`).Scan(&binary); err != nil || binary != sum {
		t.Fatalf("private file round trip: %q %v", binary, err)
	}
	var title string
	if err := dst.QueryRow(t.Context(), "SELECT title FROM commerce.products WHERE id=81").Scan(&title); err != nil || title != "Tea" {
		t.Fatalf("product: %q, %v", title, err)
	}
	if err := restore(); err != nil {
		t.Fatalf("replayed restore: %v", err)
	}
	if err := storearchive.Open(t.Context(), dst, id.String(), false); err != nil {
		t.Fatal(err)
	}
	file, err := support.New(dst, os.Getenv("ASSETS_DIR")).File(t.Context(), thread.Conversation.ID, attachment)
	if err != nil || !bytes.Equal(file.Data, photo.Bytes()) {
		t.Fatalf("restored attachment: %v", err)
	}
	restored, err := downloads.OpenObject(fileID, sum, 4)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(restored)
	restored.Close()
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("private bytes: %x %v", got, err)
	}
	var limit, used int
	var deadline time.Time
	if err := dst.QueryRow(t.Context(), `SELECT max_downloads,used,expires FROM commerce.download_access WHERE id=$1`, active).Scan(&limit, &used, &deadline); err != nil || limit != 2 || used != 1 || !deadline.Equal(expires) {
		t.Fatalf("restored entitlement: %d/%d, %v, %v", used, limit, deadline, err)
	}
	open := func(id uuid.UUID) error {
		stream, e := downloads.Open(t.Context(), dst, id, uuid.New(), "192.0.2.1", "restore-test")
		if e != nil {
			return e
		}
		var b bytes.Buffer
		if _, e = stream.WriteTo(&b); e == nil && !bytes.Equal(b.Bytes(), payload) {
			t.Fatal("restored download differs")
		}
		return e
	}
	if err := open(revoked); !errors.Is(err, downloads.ErrDenied) {
		t.Fatalf("revoked access restored: %v", err)
	}
	if err := open(active); err != nil {
		t.Fatal(err)
	}
	if err := open(active); !errors.Is(err, downloads.ErrDenied) {
		t.Fatalf("download limit reset: %v", err)
	}
	_, reader, err := downloads.ReadAttachment(t.Context(), dst, 901, shared.ID, shared.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || !bytes.Equal(content, proof) {
		t.Fatalf("restored shared attachment: %v", err)
	}
	if err := os.WriteFile(path, []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := restore(); archiveStatus(err) != 5 {
		t.Fatalf("corrupt archive: %v", err)
	}
}

// Recalculate the ZIP checksum after changing a media part so that only the
// authenticated SHA-256 from the manifest can detect the alteration.
func corruptMediaPart(t *testing.T, src, dst string) {
	t.Helper()
	archive, err := zip.OpenReader(src)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	w := zip.NewWriter(out)
	changed := false
	for _, f := range archive.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !changed && strings.HasPrefix(f.Name, "private/") && len(data) > 0 {
			data[0] ^= 1
			changed = true
		}
		member, err := w.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("missing media part")
	}
}

func TestRestoreOpenWithSealedConnectionsAndReceipts(t *testing.T) {
	for _, version := range []int{2, 3} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) { roundTripSealedArchive(t, version) })
	}
}

func roundTripSealedArchive(t *testing.T, version int) {
	src, dst := pgtest.PristinePool(t), pgtest.PristinePool(t)
	ctx := t.Context()
	oldID := pgtest.Store(t, src)
	destID := uuid.New()
	old, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	next, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	insert := func(query string, args ...any) {
		t.Helper()
		if _, err := src.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	seal := func(raw string) []byte {
		t.Helper()
		v, err := old.Public().Seal([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	payment, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	nextPayment, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PAYMENTS_SEALING_KEY", payment.Encode())
	paymentBox, err := payment.Public().Seal([]byte("provider-fixture"))
	if err != nil {
		t.Fatal(err)
	}
	insert("INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed) VALUES('stripe','test',1,'native','merchant',$1)", paymentBox)
	insert("INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,ended) VALUES('paypal','test',2,'native','merchant','owner_revoked')")
	insert("INSERT INTO notification_settings(sealed_config) VALUES($1)", seal("smtp-fixture"))
	keyID := fmt.Sprintf("%x", old.Public().KeyID())
	// The copy-in-progress S3 target carries credentials while the active library uses the local directory.
	insert(`INSERT INTO media_storage_settings(revision,backend,endpoint,region,bucket,public_base_url,path_style,sealed_credentials,sealing_key_id,state)
 VALUES(gen_random_uuid(),'s3','https://s3.example','auto','media','https://cdn.example',true,$1,$2,'copying')`, seal(`["access","secret"]`), keyID)
	insert("INSERT INTO klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES($1,$2,true,now())", seal("test-klaviyo"), keyID)
	insert(`INSERT INTO shipping_provider_connections VALUES('shippo',$1,$2,now(),'{"mode":"test"}')`, seal(`{"provider":"shippo","mode":"test","key":"test-shippo"}`), keyID)
	insert("INSERT INTO commerce.migrator_receipts(source_kind,source_id,target_type,target_id,content_digest) VALUES('woo','sample:1','order',1,sha256('sample'))")
	insert("INSERT INTO notification_deliveries(event_id,template,state) VALUES(gen_random_uuid(),'notice','pending')")
	raw := []byte("library file")
	hash := sha256.Sum256(raw)
	media := fmt.Sprintf("media/%s/%x/file.pdf", oldID, hash)
	insert("INSERT INTO commerce.media_files(id,filename,storage_key,mime_type,size_bytes,sha256) VALUES(81,'file.pdf',$1,'application/pdf',$2,$3)", media, len(raw), hash[:])
	root := t.TempDir()
	t.Setenv("ASSETS_DIR", root)
	file := filepath.Join(root, media)
	if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("SEALING_KEY", old.Encode())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("POSTGRES_DSN", src.Config().ConnString())
	t.Setenv("MERQA_STORE_ID", oldID.String())
	path := filepath.Join(t.TempDir(), "store.zip")
	if err = runStore(ctx, []string{"export", "--format", fmt.Sprint(version), "--out", path, "--job", "job-42", "--slug", "demo"}); err != nil {
		t.Fatal(err)
	}
	zipBytes, err := exec.CommandContext(ctx, os.Args[0], "store", "export", "--format", fmt.Sprint(version), "--stdout", "--job", "job-42", "--slug", "demo").Output()
	if err != nil {
		t.Fatal(err)
	}
	one, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(one, zipBytes) {
		t.Fatal("stdout is not the original ZIP", err)
	}
	archive, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	fileManifest, err := archive.Open("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Format, Shop, Job string
		Version           int               `json:"format_version"`
		SHA               map[string]string `json:"sha256"`
	}
	err = json.NewDecoder(fileManifest).Decode(&manifest)
	fileManifest.Close()
	if err != nil || manifest.Format != "merqa/store-export" || manifest.Version != version || manifest.Shop != "demo" || manifest.Job != "job-42" || len(manifest.SHA) == 0 {
		t.Fatal("wrong manifest", err)
	}
	t.Setenv("SEALING_KEY", next.Encode())
	t.Setenv("PAYMENTS_SEALING_KEY", nextPayment.Encode())
	t.Setenv("POSTGRES_DSN", dst.Config().ConnString())
	t.Setenv("MERQA_STORE_ID", destID.String())
	t.Setenv("ASSETS_DIR", t.TempDir())
	if _, err = dst.Exec(ctx, "INSERT INTO public.store_identity(store_id) VALUES($1)", destID); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(t.TempDir(), "previous")
	if err = os.WriteFile(oldFile, []byte(old.Encode()), 0600); err != nil {
		t.Fatal(err)
	}
	oldPaymentFile := filepath.Join(t.TempDir(), "previous-payment")
	if err = os.WriteFile(oldPaymentFile, []byte(payment.Encode()), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"restore", "--in", path, "--new-identity", "--previous-sealing-key-file", oldFile, "--previous-payments-sealing-key-file", oldPaymentFile}
	// The command prints what the restore recorded (regression R2: it printed nothing and the report was
	// only in public.store_restore_state). A retry of the same archive prints the same record.
	var printed bytes.Buffer
	archiveOut = &printed
	t.Cleanup(func() { archiveOut = os.Stdout })
	for range 2 {
		printed.Reset()
		if err = runStore(ctx, args); err != nil {
			t.Fatal(err)
		}
		var summary struct {
			Job                     string
			Source                  uuid.UUID `json:"source_store_id"`
			Identity                string
			Quarantined             bool
			RequiresReauthorization bool   `json:"requires_reauthorization"`
			DiscardedMail           *int64 `json:"discarded_mail"`
			DiscardedWebhooks       *int64 `json:"discarded_webhooks"`
		}
		if err = json.Unmarshal(printed.Bytes(), &summary); err != nil || strings.Count(printed.String(), "\n") != 1 {
			t.Fatalf("restore summary %q: %v", printed.String(), err)
		}
		if summary.Job != "job-42" || summary.Source != oldID || summary.Identity != "new" || !summary.Quarantined || !summary.RequiresReauthorization ||
			summary.DiscardedMail == nil || *summary.DiscardedMail != 1 || summary.DiscardedWebhooks == nil || *summary.DiscardedWebhooks != 0 {
			t.Fatalf("restore summary %s", printed.String())
		}
	}
	whileClosed := printed.String()
	for _, tc := range []struct{ query, plain string }{
		{"SELECT sealed_config FROM notification_settings", "smtp-fixture"},
		{"SELECT sealed_api_key FROM klaviyo_settings", "test-klaviyo"},
		{"SELECT sealed_credentials FROM media_storage_settings", `["access","secret"]`},
		{"SELECT sealed_credentials FROM shipping_provider_connections", `{"provider":"shippo","mode":"test","key":"test-shippo"}`},
	} {
		var box []byte
		if err = dst.QueryRow(ctx, tc.query).Scan(&box); err != nil {
			t.Fatal(err)
		}
		p, e := next.Open(box)
		if e != nil || string(p) != tc.plain {
			t.Fatal("incorrect rekey", e)
		}
	}
	var ok bool
	if err = dst.QueryRow(ctx, `SELECT NOT public.store_is_open() AND identity_mode='new' AND report->>'discarded_mail'='1'
 AND NOT EXISTS(SELECT FROM commerce.payment_grants WHERE ended IS NULL)
 AND EXISTS(SELECT FROM commerce.payment_grants WHERE ended='owner_revoked')
 AND EXISTS(SELECT FROM commerce.migrator_receipts WHERE source_id='sample:1') FROM public.store_restore_state`).Scan(&ok); err != nil || !ok {
		t.Fatalf("restore facts %t %v", ok, err)
	}
	role := "p5_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	password := uuid.NewString()
	execSQL := func(query string) {
		t.Helper()
		if _, e := dst.Exec(ctx, query); e != nil {
			t.Fatal(e)
		}
	}
	execSQL("CREATE ROLE " + role + " LOGIN PASSWORD '" + password + "'")
	defer func() { execSQL("DROP OWNED BY " + role); execSQL("DROP ROLE " + role) }()
	execSQL(roletest.Script(t, "../../../../db/roles/payments.sql", "public", role))
	dsn, err := url.Parse(dst.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	dsn.User = url.UserPassword(role, password)
	q := dsn.Query()
	q.Del("user")
	q.Del("password")
	dsn.RawQuery = q.Encode()
	t.Setenv("PAYMENTS_DB_ROLE", role)
	t.Setenv("PAYMENTS_POSTGRES_DSN", dsn.String())
	for _, command := range [][]string{{"serve", "--role", "worker"}, {"serve", "--role", "web"}, {"payments"}} {
		guard, cancel := context.WithTimeout(ctx, 5*time.Second)
		proc := exec.CommandContext(guard, os.Args[0], command...)
		if command[0] == "payments" {
			proc.Env = append(os.Environ(), "SEALING_KEY=", "SEALING_KEY_PREVIOUS=", "ADMIN_PAYMENTS_SIGNING_SEED=", "STOREFRONT_PAYMENTS_SIGNING_SEED=", "JOBS_PAYMENTS_SIGNING_SEED=")
		}
		output, err := proc.CombinedOutput()
		cancel()
		if err == nil || !bytes.Contains(output, []byte("store is quarantined")) {
			t.Fatalf("%v bypassed the restore fence: %v %s", command, err, output)
		}
	}
	var staged string
	if err = dst.QueryRow(ctx, "SELECT report->>'objects' FROM public.store_restore_state").Scan(&staged); err != nil {
		t.Fatal(err)
	}
	bodyFile := filepath.Join(staged, "library", "0")
	if err = os.Rename(bodyFile, bodyFile+".unavailable"); err != nil {
		t.Fatal(err)
	}
	if err = runStore(ctx, []string{"open"}); err == nil {
		t.Fatal("opened with unavailable restored media")
	}
	if err = dst.QueryRow(ctx, "SELECT public.store_is_open()").Scan(&ok); err != nil || ok {
		t.Fatal("failed media check released quarantine", err)
	}
	if err = os.Rename(bodyFile+".unavailable", bodyFile); err != nil {
		t.Fatal(err)
	}
	if err = runStore(ctx, []string{"open"}); err != nil {
		t.Fatal(err)
	}
	if err = dst.QueryRow(ctx, "SELECT public.store_is_open()").Scan(&ok); err != nil || !ok {
		t.Fatal("closed after open", err)
	}
	// Observation O-6: the line reports the store's state now. After store open a repeated restore
	// prints the same record with quarantined false, and still changes nothing.
	printed.Reset()
	if err = runStore(ctx, args); err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(whileClosed, `"quarantined":true`, `"quarantined":false`, 1); printed.String() != want || want == whileClosed {
		t.Fatalf("restore summary after open %q, want %q", printed.String(), want)
	}
	if err = dst.QueryRow(ctx, "SELECT public.store_is_open()").Scan(&ok); err != nil || !ok {
		t.Fatal("a repeated restore closed the store", err)
	}
	copied, err := os.ReadFile(filepath.Join(os.Getenv("ASSETS_DIR"), strings.Replace(media, oldID.String(), destID.String(), 1)))
	if err != nil || !bytes.Equal(copied, raw) {
		t.Fatal("restored object", err)
	}
}

func TestArchiveCheckIsDisposable(t *testing.T) {
	db := pgtest.PristinePool(t)
	id := pgtest.Store(t, db)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", key.Encode())
	t.Setenv("MERQA_STORE_ID", id.String())
	t.Setenv("POSTGRES_DSN", db.Config().ConnString())
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("HOME", temp)
	t.Setenv("XDG_CACHE_HOME", temp)
	var report bytes.Buffer
	archiveOut = &report
	t.Cleanup(func() { archiveOut = os.Stdout })
	for _, version := range []int{2, 3, 0} {
		report.Reset()
		args := []string{"--check", "--format", fmt.Sprint(version)}
		if version == 0 {
			args = []string{"--check", "--auto-format"}
			version = 2
		}
		if err = exportArchive(t.Context(), args); err != nil {
			t.Fatal(err)
		}
		var actual struct {
			exportzip.Metadata
			Bytes int64 `json:"bytes"`
		}
		if err = json.Unmarshal(report.Bytes(), &actual); err != nil || actual.Bytes < 1 || actual.Store != id.String() || actual.Version != version || actual.Schema != schemaversion.Head {
			t.Fatalf("preflight: %s %v", report.String(), err)
		}
		if entries, e := os.ReadDir(temp); e != nil || len(entries) != 0 {
			t.Fatalf("preflight retained files: %v %v", entries, e)
		}
	}
	for _, arg := range [][]string{{"--auto-format", "--format", "2"}, {"--job", "reuse"}, {"--out", "unexpected.zip"}, {"--stdout"}} {
		if err = exportArchive(t.Context(), append([]string{"--check"}, arg...)); !errors.Is(err, storeidentity.ErrArgument) {
			t.Fatalf("persistent preflight %v: %v", arg, err)
		}
	}
}

func TestMoveArchiveChallenge(t *testing.T) {
	ctx := t.Context()
	src, dst := pgtest.PristinePool(t), pgtest.PristinePool(t)
	id := pgtest.Store(t, src)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", key.Encode())
	t.Setenv("MERQA_STORE_ID", id.String())
	t.Setenv("POSTGRES_DSN", src.Config().ConnString())
	var output bytes.Buffer
	archiveOut = &output
	t.Cleanup(func() { archiveOut = os.Stdout })
	path := filepath.Join(t.TempDir(), "move.zip")
	challenge := fmt.Sprintf("%x", sha256.Sum256([]byte("test authorization")))
	if err := exportArchive(ctx, []string{"--out", path, "--move-challenge", challenge, "--job", "cached"}); !errors.Is(err, storeidentity.ErrArgument) {
		t.Fatalf("cached final move: %v", err)
	}
	if err := exportArchive(ctx, []string{"--out", path, "--move-challenge", challenge}); err != nil {
		t.Fatal(err)
	}
	if err := verifyArchive(ctx, []string{"--in", path}); err != nil {
		t.Fatal(err)
	}
	var receipt struct {
		Challenge string `json:"move_challenge"`
	}
	if err := json.Unmarshal(output.Bytes(), &receipt); err != nil || receipt.Challenge != challenge {
		t.Fatalf("missing authenticated challenge: %v", err)
	}
	t.Setenv("POSTGRES_DSN", dst.Config().ConnString())
	for _, args := range [][]string{nil, {"--move-challenge", strings.Repeat("0", 64)}} {
		if err := restoreArchive(ctx, append([]string{"--in", path}, args...)); !errors.Is(err, storearchive.ErrCorrupt) {
			t.Fatalf("mismatched challenge: %v", err)
		}
		var empty bool
		if err := dst.QueryRow(ctx, "SELECT NOT EXISTS (SELECT FROM public.store_restore_state) AND NOT EXISTS (SELECT FROM public.store_identity)").Scan(&empty); err != nil || !empty {
			t.Fatalf("rejected restore wrote data: %v", err)
		}
	}
	if err := restoreArchive(ctx, []string{"--in", path, "--move-challenge", challenge}); err != nil {
		t.Fatal(err)
	}
	report, err := storearchive.Summary(ctx, dst)
	if err != nil || !report.Quarantined {
		t.Fatalf("moved store opened: %v", err)
	}
	if err := restoreArchive(ctx, []string{"--in", path}); !errors.Is(err, storearchive.ErrCorrupt) {
		t.Fatalf("replay bypassed challenge: %v", err)
	}
}
