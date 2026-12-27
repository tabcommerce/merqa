package storerestore_test

import (
	"archive/zip"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"tabcommerce.io/jobs/internal/modules/storeexit"
	"tabcommerce.io/jobs/storearchive"
	"tabcommerce.io/platform/pgtest"
)

// Recompute the receipts so malformed but authenticated orders must be
// rejected by the reader itself, not just by the transport hash.
func TestRejectIncompleteModelBundle(t *testing.T) {
	ctx := t.Context()
	f := sourceFixture(t)
	if _, err := f.db.Exec(ctx, `INSERT INTO commerce.orders(id,archived,tags) VALUES(813,true,ARRAY['one','two'])`); err != nil {
		t.Fatal(err)
	}
	f.export(t)
	target := pgtest.PristinePool(t)
	src, err := zip.OpenReader(f.archive)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	original := map[string][]byte{}
	for _, entry := range src.File {
		r, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(r)
		if err = errors.Join(err, r.Close()); err != nil {
			t.Fatal(err)
		}
		original[entry.Name] = raw
	}
	const part = "native-commerce.json.part-000001"
	hash := func(b []byte) []byte { return fmt.Appendf(nil, "%x", sha256.Sum256(b)) }
	for _, field := range []string{"format_version", "archived", "tags", "guest_checkout", "business_purchase", "paid_at"} {
		t.Run(field, func(t *testing.T) {
			bundle, header, body := original["bundle.json"], original["manifest.json"], original[part]
			version := 2
			if field == "format_version" {
				version = 1
				for _, data := range []*[]byte{&bundle, &header} {
					*data = bytes.Replace(*data, []byte(`"format_version":2`), []byte(`"format_version":1`), 1)
				}
			} else {
				// Keep part offsets and byte counts identical while removing the key.
				body = bytes.Replace(body, []byte(`"`+field+`":`), []byte(`"_`+field[1:]+`":`), 1)
				if bytes.Equal(body, original[part]) {
					t.Fatal("missing fixture field")
				}
				bundle = bytes.ReplaceAll(bundle, hash(original[part]), hash(body))
				header = bytes.ReplaceAll(header, hash(original[part]), hash(body))
			}
			mac := hmac.New(sha256.New, []byte(f.key.Encode()))
			fmt.Fprintf(mac, "merqa/store-export/v%d\x00", version)
			mac.Write(bundle)
			signature := mac.Sum(nil)
			header = bytes.ReplaceAll(header, hash(original["bundle.json"]), hash(bundle))
			header = bytes.ReplaceAll(header, hash(original["manifest.mac"]), hash(signature))
			changed := map[string][]byte{part: body, "bundle.json": bundle, "manifest.mac": signature, "manifest.json": header}
			f.archive = filepath.Join(t.TempDir(), "invalid.zip")
			file, err := os.Create(f.archive)
			if err != nil {
				t.Fatal(err)
			}
			z := zip.NewWriter(file)
			for name, data := range original {
				if b, ok := changed[name]; ok {
					data = b
				}
				w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
				if err != nil {
					t.Fatal(err)
				}
				if _, err = w.Write(data); err != nil {
					t.Fatal(err)
				}
			}
			if err = errors.Join(z.Close(), file.Close()); err != nil {
				t.Fatal(err)
			}
			if err = f.restore(t.Context(), target); !errors.Is(err, storearchive.ErrCorrupt) {
				t.Fatalf("restore error: %v", err)
			}
			var member *storeexit.MemberError
			if field != "format_version" && (!errors.As(err, &member) || member.Member != "native-commerce.json") {
				t.Fatalf("fixture failed outside native member validation: %v", err)
			}
			var empty bool
			if err = target.QueryRow(t.Context(), `SELECT NOT EXISTS(SELECT FROM commerce.orders)
   AND NOT EXISTS(SELECT FROM public.store_restore_state) AND NOT EXISTS(SELECT FROM public.store_identity)
   AND NOT is_called AND last_value=1 FROM commerce.orders_id_seq`).Scan(&empty); err != nil || !empty {
				t.Fatalf("rejected bundle changed target: %v", err)
			}
		})
	}
}
