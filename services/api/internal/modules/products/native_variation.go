package products

import (
	"context"
	"errors"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
)

// Only native catalog fields. A new variation's confirmed ID and exact stock
// state come back to the editor before it can request a separate CAS.
type NativeVariationInput struct {
	SelectedOptions []SelectedOptionInput `json:"selected_options" minItems:"1" maxItems:"3"`
	SKU             string                `json:"sku,omitempty" maxLength:"100"`
	RegularPrice    string                `json:"regular_price,omitempty" pattern:"^(\\d+(\\.\\d{1,6})?)?$"`
	SalePrice       string                `json:"sale_price,omitempty" pattern:"^(\\d+(\\.\\d{1,6})?)?$"`
}

func (s *Service) CreateNativeVariation(ctx context.Context, actor audit.Actor, parent int64, in NativeVariationInput) (Variation, error) {
	return s.createVariation(ctx, actor, parent, in, "")
}

func (s *Service) CreateVariationAt(ctx context.Context, actor audit.Actor, parent int64, in NativeVariationInput, expected string) (Variation, error) {
	if expected == "" {
		return Variation{}, &adminerr.ConflictError{}
	}
	return s.createVariation(ctx, actor, parent, in, expected)
}
func (s *Service) createVariation(ctx context.Context, actor audit.Actor, parent int64, in NativeVariationInput, expected string) (Variation, error) {
	var row Variation
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		receipt := command.Receipt{Store: actor.StoreID, Operation: "admin.variation.create", Key: command.Key(ctx)}
		if receipt.Key != "" {
			repeated, err := receipt.Claim(ctx, q, struct {
				Parent int64
				Input  NativeVariationInput
			}{parent, in}, &row)
			if err != nil || repeated {
				return err
			}
		}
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
		if p.ProductKind != "variable" {
			return &adminerr.Error{Status: 422, Message: "Choose a product with options."}
		}
		product, err := nativeProduct(ctx, q, actor.StoreID, parent)
		if err != nil {
			return err
		}
		if expected != "" && product.SnapshotVersion() != expected {
			return &adminerr.ConflictError{}
		}
		ids, err := resolveSelection(product.Options, in.SelectedOptions)
		if err != nil {
			return err
		}
		id, err := q.InsertNativeVariant(ctx, sqlc.InsertNativeVariantParams{ProductID: parent, Sku: in.SKU, RegularPrice: in.RegularPrice, SalePrice: in.SalePrice, ValueIds: ids[:len(product.Options)]})
		if errors.Is(err, pgx.ErrNoRows) {
			return &adminerr.Error{Status: 422, Message: "Choose existing options, an unused combination, and a unique SKU."}
		}
		if err != nil {
			return err
		}
		n, err := q.AdvanceNativeProductVersion(ctx, sqlc.AdvanceNativeProductVersionParams{ProductID: parent, ExpectedVersion: p.Version})
		if err != nil {
			return err
		}
		if n != 1 {
			return &adminerr.ConflictError{}
		}
		rows, err := readVariations(ctx, q, actor.StoreID, parent, id)
		if err != nil {
			return err
		}
		row = rows[0]
		if err := platformevents.Publish(ctx, tx, "product.changed", parent, id); err != nil {
			return err
		}

		if receipt.Key != "" {
			if err := receipt.Finish(ctx, q, id, 1, row); err != nil {
				return err
			}
		}
		return content.RecomputeProductMemberships(ctx, tx, actor.StoreID, parent)
	})
	s.deps.Audit.Record(ctx, actor, audit.Write{Action: "variation.create", ResourceType: "product", ResourceID: strconv.FormatInt(parent, 10), Request: in}, err)
	if err != nil {
		return Variation{}, err
	}
	return row, nil
}

func publishCreatedVariants(ctx context.Context, tx pgx.Tx, store uuid.UUID, parent int64, rows []sqlc.CreateProductVariantsRow) error {
	ids := make([]int64, 0, len(rows))
	var stocked []int64
	for _, row := range rows {
		ids = append(ids, row.ID)
		if row.Stocked {
			stocked = append(stocked, row.ID)
		}
	}
	if err := platformevents.Publish(ctx, tx, "product.changed", parent, ids...); err != nil {
		return err
	}
	return platformevents.Publish(ctx, tx, "inventory.changed", parent, stocked...)
}
