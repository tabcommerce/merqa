package themes

import (
	"context"

	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestNativeCustomDataThemePublishes(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	original := doc(t, s, store, live.ID, "templates/product.json")
	body := []byte(`{"custom_data":[{"root":{"kind":"product","id":"current"},"path":[{"namespace":"custom","key":"material"}]}],"sections":{},"order":[]}`)
	if _, _, err = s.Save(ctx, store, live.ID, []Change{{Path: original.Path, Content: body, ExpectedSHA256: original.SHA256}}); err != nil {
		t.Fatal(err)
	}
	copy, err := s.Copy(ctx, store, live.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = publishReviewed(t, s, ctx, store, copy.ID, &live.ID); err != nil {
		t.Fatal(err)
	}
}
