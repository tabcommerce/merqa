package products

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var ErrBatchInvalid = errors.New("choose 1–100 different products and use separate inventory adjustments for quantities")

type BatchEditItem struct {
	ID      int64
	Product ProductInput
}
type BatchEditRow struct {
	ID      int64  `json:"id"`
	Status  string `json:"status" enum:"saved,unchanged,failed,unknown"`
	Message string `json:"message"`
}
type BatchEditResult struct {
	Rows []BatchEditRow `json:"rows"`
}

// BatchEdit commits the successful rows together. Each row has a savepoint
// so a rejected patch cannot leave partial relationship or catalog writes.
func (s *Service) BatchEdit(ctx context.Context, actor audit.Actor, items []BatchEditItem) (BatchEditResult, error) {
	if len(items) < 1 || len(items) > 100 {
		return BatchEditResult{}, ErrBatchInvalid
	}
	seen := map[int64]bool{}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if item.ID < 1 || seen[item.ID] || item.Product.StockQuantity != nil || item.Product.Digital != nil {
			return BatchEditResult{}, ErrBatchInvalid
		}
		seen[item.ID] = true
		ids = append(ids, strconv.FormatInt(item.ID, 10))
	}
	result := BatchEditResult{Rows: make([]BatchEditRow, 0, len(items))}
	before, after := map[string]any{}, map[string]any{}
	var rowError error
	var written []int64
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		for _, item := range items {
			row := BatchEditRow{ID: item.ID, Status: "saved"}
			err := pgx.BeginFunc(ctx, tx, func(child pgx.Tx) error {
				q := sqlc.New(child)
				product, err := nativeProduct(ctx, q, actor.StoreID, item.ID)
				if err != nil {
					return err
				}
				if !product.Editable {
					return ErrNotEditable
				}
				if product.Type == "variable" && (item.Product.RegularPrice != nil || item.Product.SalePrice != nil) {
					return errors.New("edit prices on individual variants")
				}
				if reflect.ValueOf(item.Product).IsZero() {
					row.Status = "unchanged"
					return nil
				}
				out, err := applyProduct(ctx, child, actor.StoreID, item.ID, item.Product, nil, "")
				if err != nil {
					return err
				}
				raw, _ := json.Marshal(item.Product)
				var patch map[string]any
				if err = json.Unmarshal(raw, &patch); err != nil {
					return err
				}
				original, _ := json.Marshal(product)
				changed, _ := json.Marshal(out)
				key := strconv.FormatInt(item.ID, 10)
				before[key], after[key] = audit.Fields(original, keys(patch)), audit.Fields(changed, keys(patch))
				return nil
			})
			if err != nil {
				rowError = err
				row.Status = "failed"
				row.Message = err.Error()
			} else if row.Status == "saved" {
				written = append(written, item.ID)
			}
			result.Rows = append(result.Rows, row)
		}
		return content.RecomputeProductMemberships(ctx, tx, actor.StoreID, written...)
	})
	if err != nil {
		return BatchEditResult{}, err
	}
	s.deps.Audit.Record(ctx, actor, audit.Write{Action: "product.batch_edit", ResourceType: "product", ResourceID: strings.Join(ids, ","), Before: before, After: after, Request: map[string]any{"ids": ids, "results": result.Rows}}, rowError)
	return result, nil
}

func (s *Service) BatchRead(ctx context.Context, store uuid.UUID, ids []int64) ([]Product, error) {
	if len(ids) < 1 || len(ids) > 100 {
		return nil, ErrBatchInvalid
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return nil, ErrBatchInvalid
		}
		seen[id] = true
	}
	var rows []Product
	_, err := readAdminProducts(ctx, sqlc.New(s.deps.DB), sqlc.ReadAdminProductsParams{LimitIds: true, IncludeIds: ids, PageSize: 100}, &rows)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]Product, len(rows))
	for _, p := range rows {
		p.PriceInformation = effectivePriceInformation(p.UnitMeasurement, p.DeliveryPeriods, nil, nil)
		byID[p.ID] = p
	}
	out := make([]Product, 0, len(rows))
	for _, id := range ids {
		if p, ok := byID[id]; ok {
			out = append(out, p)
		}
	}
	return out, nil
}
