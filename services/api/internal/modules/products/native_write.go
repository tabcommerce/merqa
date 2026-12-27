package products

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/downloads"
	"tabcommerce.io/domain/platformevents"
)

func catalogInvalid(message string) error { return &adminerr.Error{Status: 422, Message: message} }
func productPatch(in ProductInput) (map[string]any, map[string]any, error) {
	fields := map[string]any{}
	extra := map[string]any{}
	if err := validateOrganization(in); err != nil {
		return nil, nil, err
	}
	if err := in.UnitMeasurement.validate(); err != nil {
		return nil, nil, err
	}
	if err := validatePeriods(in.DeliveryPeriods); err != nil {
		return nil, nil, err
	}
	set(fields, "title", in.Name)
	set(fields, "slug", in.Slug)
	set(fields, "product_kind", in.Type)
	set(fields, "vendor", in.Vendor)
	set(fields, "product_type", in.ProductType)
	set(fields, "featured", in.Featured)
	for field, value := range map[string]*string{"description": in.Description, "short_description": in.ShortDescription} {
		if value != nil {
			clean, err := content.CleanRichHTML(*value)
			if err != nil {
				return nil, nil, err
			}
			fields[field] = clean
		}
	}
	set(fields, "seo_title", in.SEOTitle)
	set(fields, "seo_description", in.SEODescription)
	set(fields, "template_suffix", in.TemplateSuffix)
	set(fields, "sku", in.SKU)
	set(fields, "tax_status", in.TaxStatus)
	set(fields, "manage_stock", in.ManageStock)
	set(fields, "stock_status", in.StockStatus)
	set(fields, "backorders", in.Backorders)
	set(fields, "virtual", in.Virtual)
	decimal := func(key string, value *string) {
		if value == nil {
			return
		}
		if *value == "" {
			fields[key] = nil
		} else {
			fields[key] = *value
		}
	}
	decimal("weight", in.Weight)
	decimal("regular_price", in.RegularPrice)
	decimal("sale_price", in.SalePrice)
	if in.Dimensions != nil {
		decimal("length", &in.Dimensions.Length)
		decimal("width", &in.Dimensions.Width)
		decimal("height", &in.Dimensions.Height)
	}
	if in.Publication != nil {
		fields["status"] = in.Publication.Status
		fields["online_store"] = in.Publication.OnlineStore
		extra["admin_status"] = nil
	} else if in.Status != nil {
		extra["admin_status"] = *in.Status
		switch *in.Status {
		case "publish", "private":
			fields["status"] = "active"
			fields["online_store"] = *in.Status == "publish"
		case "draft", "pending":
			fields["status"] = "draft"
		default:
			return nil, nil, catalogInvalid("Invalid publication status.")
		}
	}
	if in.Name != nil && strings.TrimSpace(*in.Name) == "" {
		return nil, nil, catalogInvalid("Enter a product name.")
	}
	set(extra, "catalog_visibility", in.CatalogVisibility)
	set(extra, "unit_measurement", in.UnitMeasurement)
	set(extra, "delivery_periods", in.DeliveryPeriods)
	set(extra, "category", in.Category)
	set(extra, "customization_fields", in.CustomizationFields)
	if in.UnitMeasurement != nil && *in.UnitMeasurement == (UnitMeasurement{}) {
		extra["unit_measurement"] = nil
	}
	return fields, extra, nil
}
func productLinks(ctx context.Context, q *sqlc.Queries, store uuid.UUID, id int64, in ProductInput) error {
	if in.BrandIDs != nil {
		ids := append([]int64{}, (*in.BrandIDs)...)
		n, err := q.CountSelectedBrands(ctx, ids)
		if err != nil {
			return err
		}
		if int(n) != len(ids) {
			return catalogInvalid("Choose existing brands.")
		}
		if err = q.DeleteUnselectedProductBrands(ctx, sqlc.DeleteUnselectedProductBrandsParams{ProductID: id, Keep: ids}); err != nil {
			return err
		}
		if err = q.SelectProductBrands(ctx, sqlc.SelectProductBrandsParams{ProductID: id, Ids: ids}); err != nil {
			return err
		}
	}
	if in.Tags != nil {
		if err := q.SelectProductTags(ctx, sqlc.SelectProductTagsParams{ProductID: id, Names: *in.Tags}); err != nil {
			return err
		}
	}
	if in.Options != nil {
		return ReplaceProductOptions(ctx, q, id, *in.Options)
	}
	return nil
}
func checkProductSKUs(ctx context.Context, q *sqlc.Queries, store uuid.UUID, id int64, sku *string, variants []NewVariation) error {
	seen := map[string]bool{}
	var skus []string
	if sku != nil && *sku != "" {
		v := strings.ToLower(*sku)
		seen[v] = true
		skus = append(skus, v)
	}
	for _, row := range variants {
		if row.SKU != "" {
			v := strings.ToLower(row.SKU)
			if seen[v] {
				return catalogInvalid("Choose a unique SKU.")
			}
			seen[v] = true
			skus = append(skus, v)
		}
	}
	if len(skus) == 0 {
		return nil
	}
	used, err := q.HasCatalogSKUConflict(ctx, sqlc.HasCatalogSKUConflictParams{ExceptID: id, Skus: skus})
	if err != nil {
		return err
	}
	if used {
		return catalogInvalid("Choose a unique SKU.")
	}
	return nil
}
func (s *Service) writeProduct(ctx context.Context, a audit.Actor, id int64, in ProductInput, variants []NewVariation, key, expected string) (Product, error) {
	action := "product.update"
	if id == 0 {
		action = "product.create"
	}
	if a.SupportName != "" && in.Digital != nil {
		return Product{}, &adminerr.Error{Status: 403, Message: "File delivery requires a merchant account."}
	}
	event := audit.Write{Action: action, ResourceType: "product", ResourceID: strconv.FormatInt(id, 10), Request: in}
	var out Product
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		var err error
		out, err = applyProductAt(ctx, tx, a.StoreID, id, in, variants, key, expected)
		if err != nil {
			return err
		}
		event.ResourceID = strconv.FormatInt(out.ID, 10)
		if err := content.RecomputeProductMemberships(ctx, tx, a.StoreID, out.ID); err != nil {
			return err
		}
		if a.SupportName != "" {
			return audit.RecordSupport(ctx, sqlc.New(tx), a, event)
		}
		return nil
	})
	if a.SupportName == "" || err != nil {
		s.deps.Audit.Record(ctx, a, event, err)
	}
	if err != nil {
		return Product{}, err
	}
	return out, nil
}
func applyProduct(ctx context.Context, tx pgx.Tx, store uuid.UUID, id int64, in ProductInput, variants []NewVariation, key string) (Product, error) {
	return applyProductAt(ctx, tx, store, id, in, variants, key, "")
}
func applyProductAt(ctx context.Context, tx pgx.Tx, store uuid.UUID, id int64, in ProductInput, variants []NewVariation, key, expected string) (Product, error) {
	q := sqlc.New(tx)
	create := id == 0
	if !create && in.StockQuantity != nil {
		return Product{}, ErrStockOnUpdate
	}
	// An import source may carry no status, or one of its own.
	if in.StockStatus != nil && !validStockStatus(*in.StockStatus) {
		in.StockStatus = nil
	}
	fields, extra, err := productPatch(in)
	if err != nil {
		return Product{}, err
	}
	var out Product
	err = func() error {
		receipt := command.Receipt{Store: store, Operation: "admin.product.create", Key: key}
		if create && key != "" {
			replay, err := receipt.Claim(ctx, q, struct {
				Product  ProductInput
				Variants []NewVariation
			}{in, variants}, &out)
			if err != nil || replay {
				return err
			}
		}
		if err := q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		if err := checkProductSKUs(ctx, q, store, id, in.SKU, variants); err != nil {
			return err
		}
		if !create && (in.ManageStock != nil || in.StockStatus != nil) {
			if err := patchCatalogStock(ctx, tx, store, id, 0, in.ManageStock, in.StockStatus); err != nil {
				return err
			}
			delete(fields, "manage_stock")
			delete(fields, "stock_status")
		}
		if create && (in.ManageStock != nil || in.StockQuantity != nil || in.StockStatus != nil || slices.ContainsFunc(variants, func(v NewVariation) bool { return v.StockQuantity != nil })) {
			if err := requireInventoryWritable(ctx, q, store); err != nil {
				return err
			}
		}
		rev := int64(1)
		inc := int64(0)
		if create {
			if in.Name == nil {
				return catalogInvalid("Enter a product name.")
			}
			// A handle made from the name takes the next free suffix; one the caller chose is theirs, and
			// the constraint refuses it as slug_taken.
			var slug string
			if in.Slug != nil {
				slug = *in.Slug
			}
			if slug == "" {
				generated, err := generatedSlug(ctx, q, *in.Name)
				if err != nil {
					return err
				}
				slug = generated
			}
			fields["slug"] = slug
			kind := "simple"
			if in.Type != nil {
				kind = *in.Type
			}
			if len(variants) > 0 {
				kind = "variable"
				fields["product_kind"] = kind
			}
			var e error
			id, e = q.CreateNativeProduct(ctx, sqlc.CreateNativeProductParams{Title: *in.Name, Slug: slug, Kind: kind})
			if e != nil {
				return slugRefusal(e)
			}
			if _, ok := fields["online_store"]; !ok {
				fields["online_store"] = true
			}
			// A product says whether it tracks stock: a quantity given means it does, otherwise it does not.
			if in.ManageStock == nil {
				fields["manage_stock"] = in.StockQuantity != nil
			}
			// A new product that tracks stock opens at the quantity given, or none.
			opening := 0
			if in.StockQuantity != nil {
				opening = *in.StockQuantity
			}
			backorders, _ := fields["backorders"].(string)
			requested, _ := fields["stock_status"].(string)
			fields["stock_status"] = settledStockStatus(fields["manage_stock"] == true, opening, backorders, requested)
		} else {
			p, err := q.LockNativeCatalogProduct(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if expected != "" {
				current, err := nativeProduct(ctx, q, store, id)
				if err != nil {
					return err
				}
				if current.SnapshotVersion() != expected {
					return &adminerr.ConflictError{}
				}
				if current.Type == "variable" && (in.RegularPrice != nil || in.SalePrice != nil) {
					return &adminerr.Error{Status: 422, Code: "product_not_editable", Message: "Set prices on individual variants."}
				}
			}
			if _, err = typeChange(p.ProductKind, in.Type); err != nil {
				return err
			}
			rev = p.Version
			inc = 1
		}
		if in.ImageIDs != nil {
			count, err := q.ReplaceProductMedia(ctx, sqlc.ReplaceProductMediaParams{ProductID: id, Ids: *in.ImageIDs})
			if err != nil {
				return err
			}
			if int(count) != len(*in.ImageIDs) {
				return catalogInvalid("Choose each image from this store only once.")
			}
		}
		patch, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		meta, err := json.Marshal(extra)
		if err != nil {
			return err
		}
		n, err := q.WriteNativeProduct(ctx, sqlc.WriteNativeProductParams{ProductID: id, ExpectedVersion: rev, Increment: inc, Fields: patch, Extra: meta})
		if err != nil {
			return slugRefusal(err)
		}
		if n != 1 {
			return &adminerr.ConflictError{}
		}
		if in.Options != nil {
			resolved, err := resolveStandardColors(ctx, tx, *in.Options)
			if err != nil {
				return err
			}
			in.Options = &resolved
		}
		if err := productLinks(ctx, q, store, id, in); err != nil {
			return err
		}
		if create && in.StockQuantity != nil {
			loc, err := productLocation(ctx, q)
			if err != nil {
				return err
			}
			if *in.StockQuantity < 0 {
				loc = 0
			}
			if _, _, err := adjustInventory(ctx, tx, store, id, 0, 0, *in.StockQuantity, loc); err != nil {
				return err
			}
		}
		if len(variants) > 0 {
			if len(variants) > 2048 {
				return catalogInvalid("Choose up to 2048 variants.")
			}
			product, err := nativeProduct(ctx, q, store, id)
			if err != nil {
				return err
			}
			resolved := slices.Clone(variants)
			for i, v := range variants {
				ids, err := resolveSelection(product.Options, v.SelectedOptions)
				if err != nil {
					return err
				}
				resolved[i].SelectedOptions = ids.inputs(len(product.Options))
			}
			raw, err := json.Marshal(resolved)
			if err != nil {
				return err
			}

			if err = q.InitializeUnassignedLocation(ctx); err != nil {
				return err
			}
			loc, err := productLocation(ctx, q)
			if err != nil {
				return err
			}
			created, err := q.CreateProductVariants(ctx, sqlc.CreateProductVariantsParams{LocationID: loc, ProductID: id, Rows: raw})
			if err != nil {
				return err
			}
			if len(created) != len(variants) {
				return catalogInvalid("Choose existing options and images from this product for every variant.")
			}
			if err := publishCreatedVariants(ctx, tx, store, id, created); err != nil {
				return err
			}
		}
		if err := downloads.Save(ctx, tx, id, in.Digital); err != nil {
			if errors.Is(err, downloads.ErrInvalid) {
				return catalogInvalid("Check the files and variants assigned to this product.")
			}
			return err
		}
		out, err = nativeProduct(ctx, q, store, id)
		if err != nil {
			return err
		}
		if out.Publication.Status == "active" {
			incomplete, err := downloads.Incomplete(ctx, tx, id)
			if err != nil {
				return err
			}
			if incomplete {
				return catalogInvalid("Attach a file before publishing or turn off file delivery.")
			}
		}
		if err := platformevents.Publish(ctx, tx, "product.changed", 0, id); err != nil {
			return err
		}
		if create && key != "" {
			return receipt.Finish(ctx, q, id, rev, out)
		}
		return nil
	}()
	return out, err
}
