package storerestore_test

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"tabcommerce.io/jobs/storearchive"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestRestoreRejectsBeforeWriting(t *testing.T) {
	f := sourceFixture(t)
	f.export(t)
	db := pgtest.PristinePool(t)
	wrong, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(f.archive)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	for _, name := range []string{"manifest.json", "media/reviews.zip.part-000001", "wrong key", "nonempty target"} {
		t.Run(name, func(t *testing.T) {
			path := f.archive
			key := f.key
			want := storearchive.ErrCorrupt
			wantProducts := 0
			switch name {
			case "nonempty target":
				want = storearchive.ErrNonempty
				wantProducts = 1
				if _, err := db.Exec(t.Context(), "INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(88,'Tea','tea','active','simple')"); err != nil {
					t.Fatal(err)
				}
			case "wrong key":
				key = wrong
			default:
				path = filepath.Join(t.TempDir(), "altered.zip")
				file, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				out := zip.NewWriter(file)
				found := false
				for _, z := range archive.File {
					r, err := z.Open()
					if err != nil {
						t.Fatal(err)
					}
					w, err := out.CreateHeader(&zip.FileHeader{Name: z.Name, Method: zip.Store})
					if err != nil {
						t.Fatal(err)
					}
					if z.Name == name {
						found = true
						_, err = w.Write([]byte("invalid"))
					} else {
						_, err = io.Copy(w, r)
					}
					r.Close()
					if err != nil {
						t.Fatal(err)
					}
				}
				if err := errors.Join(out.Close(), file.Close()); err != nil || !found {
					t.Fatal("corrupt archive fixture", err)
				}
			}
			if err := storearchive.Restore(t.Context(), db, f.id.String(), path, key, f.key, nil, nil, false); !errors.Is(err, want) {
				t.Fatalf("restore error = %v, want %v", err, want)
			}
			var untouched bool
			if err := db.QueryRow(t.Context(), "SELECT NOT EXISTS(SELECT FROM public.store_identity) AND NOT EXISTS(SELECT FROM public.store_restore_state) AND NOT EXISTS(SELECT FROM public.stores) AND ((SELECT count(*) FROM commerce.products)=$1)", wantProducts).Scan(&untouched); err != nil || !untouched {
				t.Fatal("target changed", err)
			}
		})
	}
}
