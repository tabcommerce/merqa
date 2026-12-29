package marketpricing

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/business"
	"tabcommerce.io/domain/commerce/catalogstock"
)

type CatalogCompanyLocation struct {
	ID, CompanyID, Company, Name, Revision string
	CatalogIDs                             []string
}

type CatalogCompanyLocations struct {
	Version       string
	Nodes         []CatalogCompanyLocation
	HasMore       bool
	TotalAssigned int64
}

type CatalogCompanyLocationChange struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	Assigned bool   `json:"assigned"`
}

func (s *Service) CatalogCompanyLocationCounts(ctx context.Context) (map[string]int64, error) {
	rows, err := sqlc.New(s.deps.DB).CatalogCompanyLocationCounts(ctx)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int64, len(rows))
	for _, row := range rows {
		counts[row.CatalogID] = row.Total
	}
	return counts, nil
}

func (s *Service) CatalogCompanyLocations(ctx context.Context, catalog, query, after string, assignedOnly bool) (out CatalogCompanyLocations, err error) {
	cursor, e := strconv.ParseInt(after, 10, 64)
	if e != nil || cursor < 0 || strings.ContainsRune(query, 0) {
		return out, invalidList("Enter a valid search and location cursor.")
	}
	const pageSize = 50
	// The assignment total, page and catalog version belong to the same snapshot.
	err = pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		version, e := q.CatalogCompanyVersion(ctx, catalog)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrCatalogMissing
		}
		if e != nil {
			return e
		}
		out.Version = version.String()
		if out.TotalAssigned, e = q.CountCatalogCompanyLocations(ctx, catalog); e != nil {
			return e
		}
		rows, e := q.ListCatalogCompanyLocations(ctx, sqlc.ListCatalogCompanyLocationsParams{AfterID: cursor, Query: strings.TrimSpace(query), CatalogID: catalog, AssignedOnly: assignedOnly, PageSize: pageSize + 1})
		if e != nil {
			return e
		}
		out.HasMore = len(rows) > pageSize
		out.Nodes = make([]CatalogCompanyLocation, min(len(rows), pageSize))
		for i := range out.Nodes {
			row := rows[i]
			out.Nodes[i] = CatalogCompanyLocation{ID: row.ID, CompanyID: row.CompanyID, Company: row.Company, Name: row.Name, Revision: row.Revision, CatalogIDs: row.CatalogIds}
		}
		return nil
	})
	return
}

type locationCatalogPatch struct {
	ID         int64    `json:"id"`
	CatalogIDs []string `json:"catalog_ids"`
}

// Compute all changes before writing. A stale revision invalidates the entire
// request, even if that location already has the assignment the caller wanted.
func locationCatalogPatches(catalog string, locations []sqlc.LockCatalogCompanyLocationsRow, changes map[int64]CatalogCompanyLocationChange) ([]locationCatalogPatch, []string, error) {
	if len(locations) != len(changes) {
		return nil, nil, &adminerr.ConflictError{}
	}
	patches := make([]locationCatalogPatch, 0, len(locations))
	assigned := make(map[string]struct{})
	for _, location := range locations {
		change := changes[location.ID]
		if location.Revision != change.Revision {
			return nil, nil, &adminerr.ConflictError{CurrentVersion: location.Revision}
		}
		ids := location.CatalogIds
		pos := slices.Index(ids, catalog)
		if (pos >= 0) == change.Assigned {
			continue
		}
		if change.Assigned {
			if len(ids) >= business.MaxCompanyCatalogs {
				return nil, nil, invalidList("A company location can have at most %d catalogs.", business.MaxCompanyCatalogs)
			}
			ids = append(ids, catalog)
			for _, id := range ids {
				assigned[id] = struct{}{}
			}
		} else {
			ids = slices.Delete(ids, pos, pos+1)
		}
		patches = append(patches, locationCatalogPatch{ID: location.ID, CatalogIDs: ids})
	}
	return patches, slices.Collect(maps.Keys(assigned)), nil
}

func (s *Service) SaveCatalogCompanyLocations(ctx context.Context, actor audit.Actor, catalog, version string, changes []CatalogCompanyLocationChange) (updated int64, err error) {
	if len(changes) == 0 || len(changes) > 200 {
		return 0, invalidList("Choose between 1 and 200 locations.")
	}
	ids := make([]int64, 0, len(changes))
	byID := make(map[int64]CatalogCompanyLocationChange, len(changes))
	for _, change := range changes {
		id, e := strconv.ParseInt(change.ID, 10, 64)
		_, duplicate := byID[id]
		if e != nil || id <= 0 || duplicate {
			return 0, invalidList("Specify each company location once using its ID.")
		}
		byID[id] = change
		ids = append(ids, id)
	}
	// Serialize with catalog replacement first, then lock location rows in ID order.
	err = s.catalogWrite(ctx, actor.StoreID, func(q *sqlc.Queries, row settingsRow) error {
		if e := checkCatalogVersion(row, version); e != nil {
			return e
		}
		settings, e := catalogSettings(row)
		if e != nil {
			return e
		}
		if !slices.ContainsFunc(settings.Catalogs, func(c Catalog) bool { return c.ID == catalog }) {
			return ErrCatalogMissing
		}
		locations, e := q.LockCatalogCompanyLocations(ctx, ids)
		if e != nil {
			return e
		}
		patches, assigned, e := locationCatalogPatches(catalog, locations, byID)
		if e != nil || len(patches) == 0 {
			return e
		}
		if len(assigned) > 0 {
			// Validate resulting sets on addition. A currency change must never
			// prevent removing one outdated assignment at a time. Check once
			// for the whole batch. No item prices are needed for this check.
			stock := q.CatalogStock()
			shop, e := stock.NativeShop(ctx)
			if e != nil {
				return e
			}
			if _, _, e = catalogstock.LoadBuyerCatalogs(ctx, stock, shop, "", []int64{0}, assigned); errors.Is(e, catalogstock.ErrUnavailable) {
				return invalidList("Choose a catalog in the primary market's currency and precision.")
			} else if e != nil {
				return e
			}
		}
		raw, e := json.Marshal(patches)
		if e != nil {
			return e
		}
		updated, e = q.SetCompanyLocationCatalogs(ctx, raw)
		if e != nil {
			return e
		}
		if updated != int64(len(patches)) {
			return &adminerr.ConflictError{}
		}
		return nil
	})
	if err != nil {
		updated = 0
	}
	s.deps.Audit.Record(ctx, actor, audit.Write{Action: "catalog_company_locations.update", ResourceType: "catalog", ResourceID: catalog, Request: changes, After: map[string]int64{"updated": updated}}, err)
	return
}
