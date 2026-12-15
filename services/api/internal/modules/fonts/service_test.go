package fonts

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/audit"
	domain "tabcommerce.io/domain/fonts"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func fakeFont(size int, seed byte) []byte {
	body := make([]byte, size)
	copy(body, "wOF2")
	copy(body[4:], "\x00\x01\x00\x00")
	binary.BigEndian.PutUint32(body[8:], uint32(size))
	binary.BigEndian.PutUint16(body[12:], 10)
	body[size-1] = seed
	return body
}

func face(style string, weight int, subset string, seed byte) domain.Face {
	body := fakeFont(400, seed)
	return domain.Face{Style: style, Weight: weight, Subset: subset, UnicodeRange: "U+0000-00FF", Format: "woff2", SHA256: sha256.Sum256(body), Body: body}
}

func TestFontLibrary(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, pool)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	dir := t.TempDir()
	s := New(Deps{DB: pool, Assets: assetstore.Dir{Root: dir}, AssetsBaseURL: "https://assets.test/", Audit: audit.New(audit.Deps{DB: pool})})

	handle := "zz_test_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	family := domain.Family{Handle: handle, Name: "Test Sans", Category: "sans_serif", Fallback: "sans-serif", License: "OFL-1.1", Source: "fontsource:test@1.0.0",
		Faces: []domain.Face{face("normal", 400, "latin", 1), face("normal", 400, "latin-ext", 2), face("normal", 700, "latin", 3)}}

	// Import writes the files and the rows; the same source again is a no-op,
	// another source is refused (rows are written once).
	if imported, err := s.Import(ctx, family); err != nil || !imported {
		t.Fatalf("Import = %v, %v", imported, err)
	}
	if imported, err := s.Import(ctx, family); err != nil || imported {
		t.Fatalf("second Import = %v, %v", imported, err)
	}
	newer := family
	newer.Source = "fontsource:test@2.0.0"
	if _, err := s.Import(ctx, newer); !errors.Is(err, ErrExists) {
		t.Fatalf("newer source: %v", err)
	}
	for _, f := range family.Faces {
		if _, err := os.Stat(filepath.Join(dir, hexSum(f.SHA256))); err != nil {
			t.Fatalf("file not in the asset store: %v", err)
		}
	}

	// The editor's view: variants with a latin preview file.
	found, err := s.Lookup(ctx, store, []string{handle})
	if err != nil || len(found) != 1 {
		t.Fatalf("Lookup = %+v, %v", found, err)
	}
	got := found[0]
	if got.Name != "Test Sans" || got.Store || len(got.Variants) != 2 || !strings.HasPrefix(got.Variants[0].URL, "https://assets.test/"+hexSum(family.Faces[0].SHA256)+"/"+handle+"-n4-latin.woff2") {
		t.Fatalf("family = %+v", got)
	}

	// The renderer's view: every subset file.
	lib, err := s.Library(ctx, store, []string{handle, "missing_family"})
	if err != nil || len(lib) != 1 || len(lib[handle].Faces) != 3 || lib[handle].Faces[1].Subset != "latin-ext" {
		t.Fatalf("Library = %+v, %v", lib, err)
	}

	// A store upload: its own family, visible to that store only.
	actor := audit.Actor{StoreID: store}
	if _, err := s.Upload(ctx, actor, Upload{Name: "Brand Sans", Weight: 400, Style: "normal", Body: fakeFont(500, 9), Rights: false}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("upload without rights: %v", err)
	}
	if _, err := s.Upload(ctx, actor, Upload{Name: "Brand Sans", Weight: 400, Style: "normal", Body: []byte("<html>not a font</html>" + strings.Repeat(" ", 60)), Rights: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("upload of a non-font: %v", err)
	}
	brand, err := s.Upload(ctx, actor, Upload{Name: "Brand Sans", Weight: 400, Style: "normal", Body: fakeFont(500, 9), Rights: true})
	if err != nil || brand.Handle != "custom_brand_sans" || !brand.Store || len(brand.Variants) != 1 {
		t.Fatalf("upload = %+v, %v", brand, err)
	}
	if brand, err = s.Upload(ctx, actor, Upload{Name: "Brand Sans", Weight: 700, Style: "italic", Body: fakeFont(500, 10), Rights: true}); err != nil || len(brand.Variants) != 2 {
		t.Fatalf("second style = %+v, %v", brand, err)
	}
	if _, err := s.Upload(ctx, actor, Upload{Name: "Brand Sans", Weight: 700, Style: "italic", Body: fakeFont(500, 11), Rights: true}); !errors.Is(err, ErrExists) {
		t.Fatalf("same style twice: %v", err)
	}
	peerDeps := s.deps
	peerDeps.DB = peerDB
	peer := New(peerDeps)
	if found, _ := peer.Lookup(ctx, other, []string{"custom_brand_sans"}); len(found) != 0 {
		t.Fatalf("another store sees the upload: %+v", found)
	}

	// Search: the store's fonts first; a retired platform font disappears
	// from search but still resolves for saved settings.
	page, err := s.Search(ctx, store, "Sans", "", 0)
	if err != nil || len(page.Families) < 2 || page.Families[0].Handle != "custom_brand_sans" {
		t.Fatalf("Search = %+v, %v", page, err)
	}
	if _, err := s.SetStatus(ctx, handle, "retired"); err != nil {
		t.Fatal(err)
	}
	page, _ = s.Search(ctx, store, "Test Sans", "", 0)
	for _, f := range page.Families {
		if f.Handle == handle {
			t.Fatal("retired font still searchable")
		}
	}
	if lib, _ := s.Library(ctx, store, []string{handle}); len(lib) != 1 {
		t.Fatal("retired font no longer renders")
	}
}

func hexSum(sum [32]byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 64)
	for i, b := range sum {
		out[i*2], out[i*2+1] = digits[b>>4], digits[b&15]
	}
	return string(out)
}

// A font name with markup, CSS syntax or control characters is refused
// before anything is stored (the route answers 422 font_invalid); the same
// rule refuses an import whose name or unicode range is unsafe.
func TestUploadRejectsFontNameWithMarkup(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, pool)
	dir := t.TempDir()
	s := New(Deps{DB: pool, Assets: assetstore.Dir{Root: dir}, AssetsBaseURL: "https://assets.test/", Audit: audit.New(audit.Deps{DB: pool})})
	actor := audit.Actor{StoreID: store}

	for _, name := range []string{
		`Brand</style><script>alert(1)</script>`,
		`Brand"Sans`, `Brand'Sans`, `Brand\Sans`, `Brand;Sans`, `Brand{Sans}`, `Brand>`,
		"Brand\x07Sans", "Brand\nSans", "Brand Sans",
	} {
		if _, err := s.Upload(ctx, actor, Upload{Name: name, Weight: 400, Style: "normal", Body: fakeFont(500, 9), Rights: true}); !errors.Is(err, ErrInvalid) {
			t.Errorf("upload named %q: %v", name, err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("a refused upload stored %d files", len(entries))
	}
	if page, err := s.Search(ctx, store, "Brand", "", 0); err != nil || len(page.Families) != 0 {
		t.Fatalf("refused uploads are searchable: %+v, %v", page, err)
	}
	// Names that are only unusual still upload.
	if got, err := s.Upload(ctx, actor, Upload{Name: "Brand Sans Ünï 2.0 (Bold) & Co", Weight: 400, Style: "normal", Body: fakeFont(500, 9), Rights: true}); err != nil || got.Name != "Brand Sans Ünï 2.0 (Bold) & Co" {
		t.Fatalf("plain name: %+v, %v", got, err)
	}

	handle := "zz_test_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	for _, family := range []domain.Family{
		{Handle: handle, Name: `Test</style>`, Category: "sans_serif", Fallback: "sans-serif", License: "OFL-1.1", Source: "fontsource:test@1.0.0", Faces: []domain.Face{face("normal", 400, "latin", 1)}},
		{Handle: handle, Name: "Test Sans", Category: "sans_serif", Fallback: "sans-serif", License: "OFL-1.1", Source: "fontsource:test@1.0.0", Faces: []domain.Face{func() domain.Face {
			f := face("normal", 400, "latin", 1)
			f.UnicodeRange = "U+0000-00FF;} body{color:red}"
			return f
		}()}},
	} {
		if _, err := s.Import(ctx, family); !errors.Is(err, ErrInvalid) {
			t.Errorf("import %q %q: %v", family.Name, family.Faces[0].UnicodeRange, err)
		}
	}
}
