package marketpricing

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/business"
)

func TestCatalogCompanyLocationLimit(t *testing.T) {
	ids := make([]string, business.MaxCompanyCatalogs)
	for i := range ids {
		ids[i] = fmt.Sprintf("price-%d", i)
	}
	locations := []sqlc.LockCatalogCompanyLocationsRow{{ID: 1, Revision: "1", CatalogIds: ids}}
	changes := map[int64]CatalogCompanyLocationChange{1: {Revision: "1", Assigned: true}}
	var invalid *PriceListError
	if _, _, err := locationCatalogPatches("new", locations, changes); !errors.As(err, &invalid) {
		t.Fatalf("exceeded per-location limit: %v", err)
	}
	if patches, _, err := locationCatalogPatches(ids[0], locations, changes); err != nil || len(patches) != 0 {
		t.Fatalf("no-op at limit: %+v %v", patches, err)
	}
	locations[0].CatalogIds = ids[:len(ids)-1]
	patches, assigned, err := locationCatalogPatches("new", locations, changes)
	if err != nil || len(patches) != 1 || len(assigned) != business.MaxCompanyCatalogs || !slices.Contains(assigned, "new") || patches[0].CatalogIDs[len(ids)-1] != "new" {
		t.Fatalf("assignment at limit: %+v %v %v", patches, assigned, err)
	}
}

func TestCatalogCompanyLocationStaleBatch(t *testing.T) {
	locations := []sqlc.LockCatalogCompanyLocationsRow{{ID: 1, Revision: "1"}, {ID: 2, Revision: "2", CatalogIds: []string{"trade"}}}
	changes := map[int64]CatalogCompanyLocationChange{1: {Revision: "1", Assigned: true}, 2: {Revision: "1", Assigned: true}}
	var conflict *adminerr.ConflictError
	if patches, _, err := locationCatalogPatches("trade", locations, changes); !errors.As(err, &conflict) || len(patches) != 0 {
		t.Fatalf("stale no-op must abort other updates: %+v %v", patches, err)
	}
}
