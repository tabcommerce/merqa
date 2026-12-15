package reviews

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	model "tabcommerce.io/domain/reviews"
)

// ImportProduct and ImportRow are the parser's normalized shapes (domain/reviews.ParseImport).
type ImportProduct = model.ImportProduct
type ImportRow = model.ImportRow

type ImportRequest struct {
	DryRun bool        `json:"dry_run" doc:"Validate and match products without writing anything"`
	Status string      `json:"status,omitempty" enum:"approve,hold" doc:"Publish imported reviews (default) or hold them for moderation"`
	Rows   []ImportRow `json:"rows" minItems:"1" maxItems:"25"`
}

type ImportResult struct {
	Line      int      `json:"line"`
	Key       string   `json:"key"`
	Outcome   string   `json:"outcome" enum:"ready,created,exists,invalid,failed"`
	ProductID int64    `json:"product_id,omitempty"`
	ReviewID  int64    `json:"review_id,omitempty"`
	Field     string   `json:"field,omitempty"`
	Error     string   `json:"error,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

// Import writes (or with DryRun checks) one batch of parsed review rows into the store. Products are
// matched in the store's own catalog; a row whose key the store already holds is reported as existing
// and not written again, and an invalid row is reported without failing the rest of the batch.
func (s *Service) Import(ctx context.Context, a audit.Actor, in ImportRequest) ([]ImportResult, error) {
	scope := NativeScope(a.StoreID)
	var photos *ImportPhotos
	if s.importMedia != nil {
		photos = NewImportPhotos(*s.importMedia, scope)
	}
	out, err := (RecordStore{s.deps.DB}).Import(ctx, scope, in, CatalogProducts(s.deps.DB), photos)
	if !in.DryRun {
		counts := map[string]int{}
		for _, r := range out {
			counts[r.Outcome]++
		}
		s.deps.Audit.Record(ctx, a, audit.Write{Action: "review.import", ResourceType: "review", Request: map[string]any{"rows": len(in.Rows), "status": in.Status}, After: counts}, err)
	}
	return out, err
}

// CatalogProducts resolves import references in the store's product tables: by product or variant
// ID, else by SKU (the product's or one of its variants'), else by handle. A variant resolves to its
// product. A reference that names more than one product resolves to none.
func CatalogProducts(db *pgxpool.Pool) ImportProductResolver {
	return func(ctx context.Context, scope RecordScope, refs []ImportProduct) (map[ImportProduct]int64, error) {
		type ref struct {
			N      int    `json:"n"`
			ID     int64  `json:"id"`
			SKU    string `json:"sku"`
			Handle string `json:"handle"`
		}
		in := make([]ref, len(refs))
		for i, r := range refs {
			in[i] = ref{N: i, ID: r.ID, SKU: r.SKU, Handle: r.Handle}
		}
		payload, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		rows, err := sqlc.New(db).ResolveReviewImportProducts(ctx, payload)
		if err != nil {
			return nil, err
		}
		matches := map[ImportProduct]int64{}
		for _, row := range rows {
			if row.N < 0 || int(row.N) >= len(refs) {
				continue
			}
			key := refs[row.N]
			if existing, ok := matches[key]; ok && existing != row.ProductID {
				matches[key] = 0
			} else {
				matches[key] = row.ProductID
			}
		}
		return matches, nil
	}
}
