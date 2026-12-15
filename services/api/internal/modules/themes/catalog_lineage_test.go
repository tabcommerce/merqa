package themes

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestOnlyCatalogInstallGrantsOfficialLineage(t *testing.T) {
	ctx := context.Background()
	s := catalogTestService(t)
	store := pgtest.Store(t, s.deps.DB)

	old, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	files, err := s.starterFiles()
	if err != nil {
		t.Fatal(err)
	}
	req := seedCatalogRelease(t, s, uuid.Nil, "atelier", s.deps.Starter.Version, "Atelier", files)
	entry := catalogEntry(t, s, "atelier")
	check := func(id uuid.UUID, official bool) {
		t.Helper()
		got, _, err := s.Get(ctx, store, id)
		if err != nil {
			t.Fatal(err)
		}
		if official != (got.CatalogSource != nil) {
			t.Fatalf("wrong lineage: %+v", got)
		}
		if official && (got.CatalogSource.EntryID != entry || got.CatalogSource.ReleaseID != req.ReleaseID) {
			t.Fatalf("wrong mapped release: %+v", got)
		}
	}
	check(old.ID, false)
	installed, err := s.InstallOfficial(ctx, store, entry, req)
	if err != nil {
		t.Fatal(err)
	}
	check(installed.ID, true)
	copy, err := s.Copy(ctx, store, installed.ID, "Copy")
	if err != nil {
		t.Fatal(err)
	}
	check(copy.ID, true)
	fresh, err := s.ImportZIP(ctx, store, uuid.New(), "Atelier", zipTheme(t, files))
	if err != nil {
		t.Fatal(err)
	}
	check(fresh.ID, false)
}
