package fonts

import (
	"context"
	"errors"
	"os"
	"testing"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestStoreFontUploadQuota(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, pool)
	dir := t.TempDir()
	s := New(Deps{DB: pool, Assets: assetstore.Dir{Root: dir}, AssetsBaseURL: "https://assets.test/", Audit: audit.New(audit.Deps{DB: pool})})
	s.familyLimit, s.byteLimit = 2, 1500
	actor := audit.Actor{StoreID: store}
	upload := func(name string, weight int, size int, seed byte) error {
		_, err := s.Upload(ctx, actor, Upload{Name: name, Weight: weight, Style: "normal", Body: fakeFont(size, seed), Rights: true})
		return err
	}
	if err := upload("Quota One", 400, 500, 1); err != nil {
		t.Fatal(err)
	}
	if err := upload("Quota Two", 400, 500, 2); err != nil {
		t.Fatal(err)
	}
	stored := func() int { entries, _ := os.ReadDir(dir); return len(entries) }
	before := stored()
	if err := upload("Quota Three", 400, 500, 3); !errors.Is(err, ErrQuota) {
		t.Fatalf("third family: %v", err)
	}
	// Another style of a family adds bytes, not a family.
	if err := upload("Quota One", 700, 600, 4); !errors.Is(err, ErrQuota) {
		t.Fatalf("over the byte quota: %v", err)
	}
	if stored() != before {
		t.Fatal("a refused upload was written to the asset store")
	}
	if err := upload("Quota One", 700, 400, 5); err != nil {
		t.Fatalf("within both quotas: %v", err)
	}
}
