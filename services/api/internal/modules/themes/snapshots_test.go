package themes

import (
	"testing"

	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

// A store that cannot capture previews says so, rather than leave every theme waiting for a picture
// that nothing will take.
func TestSnapshotStateWithoutACapturer(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	deps := Deps{DB: db, Assets: assetstore.Dir{Root: t.TempDir()}}
	installed, err := New(deps).InstallStarter(t.Context(), store, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		enabled      bool
		stored, want string
	}{
		{true, "pending", "pending"}, {true, "capturing", "capturing"}, {true, "failed", "failed"}, {true, "ready", "ready"},
		{false, "pending", "unavailable"}, {false, "capturing", "unavailable"}, {false, "failed", "unavailable"}, {false, "ready", "ready"},
	} {
		if _, err := db.Exec(t.Context(), `INSERT INTO theme_snapshots(theme_id,state) VALUES($1,$2) ON CONFLICT(theme_id) DO UPDATE SET state=excluded.state`, installed.ID, c.stored); err != nil {
			t.Fatal(err)
		}
		deps.SnapshotsEnabled = c.enabled
		s := New(deps)
		list, err := s.List(t.Context(), store)
		if err != nil || len(list) != 1 {
			t.Fatal(list, err)
		}
		one, _, err := s.Get(t.Context(), store, installed.ID)
		if err != nil {
			t.Fatal(err)
		}
		if list[0].SnapshotState != c.want || one.SnapshotState != c.want {
			t.Errorf("enabled=%v %s: list %q, get %q, want %q", c.enabled, c.stored, list[0].SnapshotState, one.SnapshotState, c.want)
		}
	}
}
