// Package products manages the store catalog and inventory in PostgreSQL.
package products

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
)

// PartialError: a variant batch saved some variants and refused others.
type PartialError struct {
	Saved   []Variation
	Message string
}

func (e *PartialError) Error() string {
	return "some variants were not saved: " + e.Message
}

var (
	ErrNotFound    = errors.New("product not found")
	ErrNotEditable = errors.New("this product type is managed in WordPress")
	ErrTypeChange  = errors.New("only a simple product can be turned into one with variants")
	// ErrStockOnUpdate: a save never carries a quantity, so it cannot undo a
	// sale made since the form was opened (PRD FR-05).
	ErrStockOnUpdate = errors.New("adjust the quantity with an inventory adjustment, not by saving the product")
)

type auditRecorder interface {
	Record(context.Context, audit.Actor, audit.Write, error)
}

type Deps struct {
	DB     postgres.DB
	Logger *slog.Logger

	Audit auditRecorder
}

type Service struct {
	deps Deps
}

func New(deps Deps) *Service {
	return &Service{deps: deps}
}

type ListQuery struct {
	Vendor      string
	ProductType string
	Page        int
	PerPage     int
	Search      string
	Lifecycle   string
	Status      string // "" for every status except trash
	Collection  int64
	// Store-scoped classification IDs.
	Brand int64
	Tag   int64
	// StockStatus filters on instock, outofstock or onbackorder.
	StockStatus string
	IncludeIDs  *[]int64
	ExcludeIDs  []int64
	Sort        string
}

// List returns one page and the total number of products matching.
func (s *Service) List(ctx context.Context, storeID uuid.UUID, q ListQuery) ([]ProductSummary, adminerr.Result, error) {
	if q.IncludeIDs != nil && len(*q.IncludeIDs) == 0 {
		return []ProductSummary{}, adminerr.Result{}, nil
	}
	args := sqlc.ReadAdminProductsParams{ListSummary: true, BrandID: q.Brand, TagID: q.Tag, CollectionID: q.Collection,
		Lifecycle: q.Lifecycle, AdminStatus: q.Status, Vendor: q.Vendor, ProductType: q.ProductType, StockStatus: q.StockStatus, Search: q.Search,
		ExcludeIds: q.ExcludeIDs, Sort: q.Sort, PageSize: int32(q.PerPage), PageOffset: int64(q.Page-1) * int64(q.PerPage)}
	if q.IncludeIDs != nil {
		args.LimitIds = true
		args.IncludeIds = *q.IncludeIDs
	}
	var out []ProductSummary
	result, err := readAdminProducts(ctx, sqlc.New(s.deps.DB), args, &out)
	return out, result, err
}

func readAdminProducts(ctx context.Context, q *sqlc.Queries, args sqlc.ReadAdminProductsParams, out any) (adminerr.Result, error) {

	if args.PageSize < 1 {
		return adminerr.Result{}, errors.New("invalid product page size")
	}
	row, err := q.ReadAdminProducts(ctx, args)
	if err != nil {
		return adminerr.Result{}, err
	}
	res := adminerr.Result{Total: int(row.Total), TotalPages: int((row.Total + int64(args.PageSize) - 1) / int64(args.PageSize))}
	return res, json.Unmarshal(row.Items, out)
}

func nativeProduct(ctx context.Context, q *sqlc.Queries, store uuid.UUID, id int64) (Product, error) {
	if id < 1 {
		return Product{}, ErrNotFound
	}
	var rows []Product
	_, err := readAdminProducts(ctx, q, sqlc.ReadAdminProductsParams{ID: id, PageSize: 1}, &rows)
	if err != nil {
		return Product{}, err
	}
	if len(rows) == 0 {
		return Product{}, ErrNotFound
	}
	p := rows[0]
	p.PriceInformation = effectivePriceInformation(p.UnitMeasurement, p.DeliveryPeriods, nil, nil)
	return p, nil
}
func (s *Service) Get(ctx context.Context, store uuid.UUID, id int64) (Product, error) {
	return nativeProduct(ctx, sqlc.New(s.deps.DB), store, id)
}

func VariationVersion(rows []Variation) string { return digest(rows) }

func (s *Service) Variations(ctx context.Context, store uuid.UUID, id int64) ([]Variation, error) {
	return readVariations(ctx, sqlc.New(s.deps.DB), store, id)
}
func readVariations(ctx context.Context, q *sqlc.Queries, store uuid.UUID, parent int64, variants ...int64) ([]Variation, error) {

	raw, err := q.ReadNativeVariations(ctx, sqlc.ReadNativeVariationsParams{ProductID: parent, VariantIds: variants})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var out []Variation
	if err = json.Unmarshal(raw.Items, &out); err != nil {
		return nil, err
	}
	var parentDefaults struct {
		Measurement *UnitMeasurement `json:"unit_measurement"`
		Periods     []DeliveryPeriod `json:"delivery_periods"`
	}
	if err = json.Unmarshal(raw.ParentDefaults, &parentDefaults); err != nil {
		return nil, err
	}
	for i := range out {
		v := &out[i]
		v.PriceInformation = effectivePriceInformation(v.UnitMeasurement, v.DeliveryPeriods, parentDefaults.Measurement, parentDefaults.Periods)
	}
	return out, nil
}

func (s *Service) Create(ctx context.Context, actor audit.Actor, in ProductInput) (Product, error) {
	return s.CreateWithVariations(ctx, actor, in, nil, command.Key(ctx))
}

type NewVariation struct {
	SelectedOptions []SelectedOptionInput `json:"selected_options" minItems:"1" maxItems:"3"`
	RegularPrice    string                `json:"regular_price" pattern:"^\\d+(\\.\\d{1,6})?$"`
	SalePrice       string                `json:"sale_price,omitempty" pattern:"^(\\d+(\\.\\d{1,6})?)?$"`
	SKU             string                `json:"sku,omitempty" maxLength:"100"`
	StockQuantity   *int                  `json:"stock_quantity,omitempty" minimum:"-1000000" maximum:"1000000"`
	ImageID         *int64                `json:"image_id,omitempty" minimum:"1"`
}

func (s *Service) CreateWithVariations(ctx context.Context, actor audit.Actor, in ProductInput, variations []NewVariation, key string) (Product, error) {
	return s.writeProduct(ctx, actor, 0, in, variations, key, "")
}

func catalogStock(current StockState, manage *bool, status *string) StockState {
	next := current
	if manage != nil && *manage != current.ManageStock {
		next.ManageStock = *manage
		if !*manage {
			next.Quantity = nil
		} else if next.Quantity == nil {
			next.Quantity = new(int)
			next.StockStatus = "outofstock"
		}
	}
	if status != nil {
		next.StockStatus = *status
	}
	return next
}

// Update saves the fields in ProductInput; fields left out stay as they are.
func (s *Service) Update(ctx context.Context, actor audit.Actor, id int64, in ProductInput) (Product, error) {
	return s.writeProduct(ctx, actor, id, in, nil, "", "")
}

// SnapshotVersion covers exactly the product projection a conditional editor read.
func (p Product) SnapshotVersion() string { return digest(p) }

func (s *Service) UpdateAt(ctx context.Context, actor audit.Actor, id int64, in ProductInput, expected string) (Product, error) {
	if expected == "" || id < 1 {
		return Product{}, &adminerr.ConflictError{}
	}
	return s.writeProduct(ctx, actor, id, in, nil, "", expected)
}

func (s *Service) Trash(ctx context.Context, a audit.Actor, id int64) error {
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		p, err := q.LockNativeCatalogProduct(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		members, err := q.ListProductCollectionMemberships(ctx, id)
		if err != nil {
			return err
		}
		var collections []int64
		for _, m := range members {
			collections = append(collections, m.ID)
		}
		variants, err := q.DeleteNativeProduct(ctx, sqlc.DeleteNativeProductParams{ProductID: id, ExpectedVersion: p.Version})
		if errors.Is(err, pgx.ErrNoRows) {
			return &adminerr.ConflictError{}
		}
		if err != nil {
			return err
		}
		if err := platformevents.Publish(ctx, tx, "product.deleted", id, variants...); err != nil {
			return err
		}
		if err := platformevents.Publish(ctx, tx, "product.deleted", 0, id); err != nil {
			return err
		}
		revised, err := q.RemoveDeletedProductFromCollectionSources(ctx, id)
		if err != nil {
			return err
		}
		return platformevents.Publish(ctx, tx, "collection.changed", 0, append(collections, revised...)...)
	})
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "product.trash", ResourceType: "product", ResourceID: adminerr.ID(id)}, err)
	return err
}

// ErrVariationsInvalid: nothing to do, too many items, or one variant both updated and deleted.
var ErrVariationsInvalid = errors.New("send 1 to 100 variant updates and deletions, each variant at most once")

// VariationsChange updates and deletes variations of one product in one transaction.
type VariationsChange struct {
	ExpectedVersion string
	Update          []VariationInput
	Delete          []int64
}

// DeletePermission is what deleting catalog records for good needs on top of
// products.write; trashing a product stays recoverable but needs it too.
const DeletePermission = "products.delete"

// Permission is what the change needs: DeletePermission when it deletes
// variations, products.write otherwise.
func (c VariationsChange) Permission() string {
	if len(c.Delete) > 0 {
		return DeletePermission
	}
	return "products.write"
}

// VariationFailure is a variant Woo (or the product check) refused.
type VariationFailure struct {
	ID      int64  `json:"id"`
	Message string `json:"message"`
}

// VariationsResult reports every variant: saved, deleted, or failed with why.
type VariationsResult struct {
	Saved   []Variation        `json:"variations"`
	Deleted []int64            `json:"deleted"`
	Failed  []VariationFailure `json:"failed"`
}

func (c VariationsChange) validate() error {
	if n := len(c.Update) + len(c.Delete); n < 1 || n > 100 {
		return ErrVariationsInvalid
	}
	for _, v := range c.Update {
		if err := validatePeriods(v.DeliveryPeriods); err != nil {
			return err
		}
		if err := v.UnitMeasurement.validate(); err != nil {
			return err
		}
	}
	seen := map[int64]bool{}
	for _, id := range append(slicesIDs(c.Update), c.Delete...) {
		if id <= 0 || seen[id] {
			return ErrVariationsInvalid
		}
		seen[id] = true
	}
	return nil
}

func slicesIDs(in []VariationInput) []int64 {
	out := make([]int64, len(in))
	for i, v := range in {
		out[i] = v.ID
	}
	return out
}

// UpdateVariations saves several variations in one batch; any refusal is a PartialError.
func (s *Service) UpdateVariations(ctx context.Context, actor audit.Actor, id int64, in []VariationInput) ([]Variation, error) {
	res, err := s.ChangeVariations(ctx, actor, id, VariationsChange{Update: in})
	if err != nil {
		return nil, err
	}
	if len(res.Failed) > 0 {
		refused := make([]string, len(res.Failed))
		for i, f := range res.Failed {
			refused[i] = f.Message
		}
		return res.Saved, &PartialError{Saved: res.Saved, Message: strings.Join(refused, "; ")}
	}
	return res.Saved, nil
}

// ChangeVariations commits its eligible rows together and identifies every refused child.
func (s *Service) ChangeVariations(ctx context.Context, a audit.Actor, parent int64, in VariationsChange) (VariationsResult, error) {
	if err := in.validate(); err != nil {
		return VariationsResult{}, err
	}
	result := VariationsResult{Saved: []Variation{}, Deleted: []int64{}, Failed: []VariationFailure{}}
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		p, err := q.LockNativeCatalogProduct(ctx, parent)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if in.ExpectedVersion != "" {
			rows, err := readVariations(ctx, q, a.StoreID, parent)
			if err != nil {
				return err
			}
			if VariationVersion(rows) != in.ExpectedVersion {
				return &adminerr.ConflictError{}
			}
		}
		patches := append([]VariationInput{}, in.Update...)
		for i := range patches {
			patches[i].ManageStock = nil
			patches[i].StockStatus = nil
		}
		updates, err := json.Marshal(patches)
		if err != nil {
			return err
		}
		changes, err := q.ApplyNativeVariantChanges(ctx, sqlc.ApplyNativeVariantChangesParams{ProductID: parent, Updates: updates, DeleteIds: in.Delete})
		if err != nil {
			return err
		}
		if err = updateSelections(ctx, q, parent, in.Update, changes.SavedIds); err != nil {
			return err
		}
		for _, v := range in.Update {
			if (v.ManageStock != nil || v.StockStatus != nil) && slices.Contains(changes.SavedIds, v.ID) {
				if err := patchCatalogStock(ctx, tx, a.StoreID, parent, v.ID, v.ManageStock, v.StockStatus); err != nil {
					return err
				}
			}
		}
		if len(changes.SavedIds)+len(changes.DeletedIds) > 0 {
			n, err := q.AdvanceNativeProductVersion(ctx, sqlc.AdvanceNativeProductVersionParams{ProductID: parent, ExpectedVersion: p.Version})
			if err != nil {
				return err
			}
			if n != 1 {
				return &adminerr.ConflictError{}
			}
		}
		if err := platformevents.Publish(ctx, tx, "product.changed", parent, changes.SavedIds...); err != nil {
			return err
		}
		if err := platformevents.Publish(ctx, tx, "product.deleted", parent, changes.DeletedIds...); err != nil {
			return err
		}
		saved := map[int64]Variation{}
		if len(changes.SavedIds) > 0 {
			rows, err := readVariations(ctx, q, a.StoreID, parent, changes.SavedIds...)
			if err != nil {
				return err
			}
			for _, v := range rows {
				saved[v.ID] = v
			}
		}
		for _, v := range in.Update {
			if updated, ok := saved[v.ID]; ok {
				result.Saved = append(result.Saved, updated)
			} else {
				result.Failed = append(result.Failed, VariationFailure{ID: v.ID, Message: "Check the variant, SKU and image, then reload before saving."})
			}
		}
		for _, id := range in.Delete {
			if slices.Contains(changes.DeletedIds, id) {
				result.Deleted = append(result.Deleted, id)
			} else {
				result.Failed = append(result.Failed, VariationFailure{ID: id, Message: "The variant is unavailable or has reserved stock."})
			}
		}
		return content.RecomputeProductMemberships(ctx, tx, a.StoreID, parent)
	})
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "variation.change", ResourceType: "product", ResourceID: adminerr.ID(parent), Request: in}, err)
	if err != nil {
		return VariationsResult{}, err
	}
	return result, nil
}

// GenerateVariations makes a variation for every combination of the
// product's options that has none yet.
func (s *Service) GenerateVariations(ctx context.Context, actor audit.Actor, id int64, regularPrice string) (int, error) {
	var count int
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		parent, err := q.LockNativeCatalogProduct(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if parent.ProductKind != "variable" {
			return catalogInvalid("Choose a variable product.")
		}
		p, err := nativeProduct(ctx, q, actor.StoreID, id)
		if err != nil {
			return err
		}
		rows, err := readVariations(ctx, q, actor.StoreID, id)
		if err != nil {
			return err
		}
		if len(p.Options) == 0 {
			return nil
		}
		if len(p.Options) > 3 {
			return catalogInvalid("Choose up to three options.")
		}
		seen := map[combination]bool{}
		for _, v := range rows {
			seen[selectionKey(v)] = true
		}
		combos := []combination{{}}
		for i, o := range p.Options {
			if len(o.Values) == 0 {
				return nil
			}
			if len(combos) > 2048/len(o.Values) {
				return catalogInvalid("The product has more than 2048 combinations.")
			}
			next := make([]combination, 0, len(combos)*len(o.Values))
			for _, partial := range combos {
				for _, v := range o.Values {
					partial[i] = v.ID
					next = append(next, partial)
				}
			}
			combos = next
		}
		var pending []NewVariation
		for _, ids := range combos {
			if !seen[ids] {
				pending = append(pending, NewVariation{SelectedOptions: ids.inputs(len(p.Options)), RegularPrice: regularPrice})
			}
		}
		if len(pending) == 0 {
			return nil
		}
		raw, err := json.Marshal(pending)
		if err != nil {
			return err
		}

		created, err := q.CreateProductVariants(ctx, sqlc.CreateProductVariantsParams{ProductID: id, Rows: raw})
		if err != nil {
			return err
		}
		if len(created) != len(pending) {
			return catalogInvalid("Invalid variant combinations.")
		}
		count = len(created)
		if err := publishCreatedVariants(ctx, tx, actor.StoreID, id, created); err != nil {
			return err
		}
		if err := platformevents.Publish(ctx, tx, "product.changed", 0, id); err != nil {
			return err
		}

		changed, err := q.AdvanceNativeProductVersion(ctx, sqlc.AdvanceNativeProductVersionParams{ProductID: id, ExpectedVersion: parent.Version})
		if err != nil {
			return err
		}
		if changed != 1 {
			return &adminerr.ConflictError{}
		}
		return content.RecomputeProductMemberships(ctx, tx, actor.StoreID, id)
	})
	s.deps.Audit.Record(ctx, actor, audit.Write{Action: "variation.generate", ResourceType: "product", ResourceID: strconv.FormatInt(id, 10), After: map[string]int{"count": count}}, err)
	if err != nil {
		return 0, err
	}
	return count, nil
}

// Tags returns the most used product tags, for suggestions.
func (s *Service) Tags(ctx context.Context, storeID uuid.UUID) ([]ProductTerm, error) {
	rows, err := sqlc.New(s.deps.DB).ReadTagSuggestions(ctx)
	out := make([]ProductTerm, 0, len(rows))
	for _, row := range rows {
		out = append(out, ProductTerm{ID: row.ID, Name: row.Name, Count: int(row.Count)})
	}
	return out, err
}

// typeChange is the type an update may send. Adding options to a simple
// product makes it variable; Woo keeps its fields and the variants are
// created afterwards. The reverse would orphan the variants, so it is refused.
func typeChange(current string, requested *string) (*string, error) {
	if requested == nil || *requested == current {
		return nil, nil
	}
	if current == "simple" && *requested == "variable" {
		return requested, nil
	}
	return nil, ErrTypeChange
}

func set[T any](b map[string]any, key string, v *T) {
	if v != nil {
		b[key] = *v
	}
}

func keys(b map[string]any) []string {
	out := make([]string, 0, len(b))
	for k := range b {
		out = append(out, k)
	}
	return out
}
