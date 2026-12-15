package customerevents

import (
	"tabcommerce.io/platform/pgtest"
	"testing"

	"github.com/google/uuid"
)

// Moved from the deleted channels module test (TestChannelProductsAndRetryScope): the container
// is validated, normalized, store scoped and clearable, and a change invalidates cached pages.
func TestTagManagerContainer(t *testing.T) {
	f := setup(t)
	generation := func(store uuid.UUID) (n int64) {
		t.Helper()
		_ = f.db.QueryRow(f.ctx, `SELECT COALESCE((SELECT generation FROM edge_cache_state WHERE true),0)`).Scan(&n)
		return n
	}
	if _, err := f.s.SaveTag(f.ctx, f.store, "https://untrusted.example"); err != ErrContainer {
		t.Fatalf("accepted script URL: %v", err)
	}
	if id, err := f.s.SaveTag(f.ctx, f.store, " gtm-test123 "); err != nil || id != "GTM-TEST123" {
		t.Fatalf("save %q %v", id, err)
	}
	before := generation(f.store)
	if _, err := f.s.SaveTag(f.ctx, f.store, "GTM-TEST123"); err != nil || generation(f.store) != before {
		t.Fatalf("an unchanged container invalidated pages: %v", err)
	}
	if tag, err := f.s.Tag(f.ctx, f.store); err != nil || tag != "GTM-TEST123" {
		t.Fatalf("read %q %v", tag, err)
	}
	if tag, err := New(Deps{DB: pgtest.IsolatedPool(t)}).Tag(f.ctx, uuid.New()); err != nil || tag != "" {
		t.Fatal("tag leaked across stores")
	}
	if id, err := f.s.SaveTag(f.ctx, f.store, ""); err != nil || id != "" || generation(f.store) != before+1 {
		t.Fatalf("clear %q %v", id, err)
	}
	if tag, _ := f.s.Tag(f.ctx, f.store); tag != "" {
		t.Fatal("cleared container still read")
	}
}
