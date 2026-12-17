package products

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/storefronturls"
	"tabcommerce.io/api/internal/modules/translations"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/platformevents"
)

// ImportCategories converts source categories inside the migration page transaction.
func ImportCategories(ctx context.Context, tx pgx.Tx, store, source uuid.UUID, categories []SourceCategory) ([]CategoryCollection, error) {
	return convertCategories(ctx, tx, store, source, categories, true)
}

func convertCategories(ctx context.Context, tx pgx.Tx, store, source uuid.UUID, categories []SourceCategory, refresh bool) ([]CategoryCollection, error) {
	order, members, err := planCategories(categories)
	if err != nil {
		return nil, err
	}
	out := make([]CategoryCollection, 0, len(order))
	q := sqlc.New(tx)
	if err := q.LockNativeCatalogWrites(ctx); err != nil {
		return nil, err
	}
	var products []int64
	for _, ids := range members {
		products = append(products, ids...)
	}
	slices.Sort(products)
	products = slices.Compact(products)
	n, err := q.CountExistingNativeProducts(ctx, products)
	if err != nil {
		return nil, err
	}
	if int(n) != len(products) {
		return nil, catalogInvalid("A source category names a product that is not in this store.")
	}
	receipts, err := q.SourceConversionReceipts(ctx, source)
	if err != nil {
		return nil, err
	}
	mapped, paths := map[int64]int64{}, map[string]int64{}
	for _, r := range receipts {
		mapped[r.CategoryID], paths[r.OriginalPath] = r.CollectionID, r.CategoryID
	}
	for _, c := range order {
		if owner, ok := paths[c.Path]; ok && owner != c.ID || !ok && mapped[c.ID] != 0 && !refresh {
			return nil, storefronturls.ErrConversionConflict
		}
	}
	handles, err := q.CollectionHandles(ctx)
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{"": true, "all": true}
	for _, h := range handles {
		taken[h] = true
	}
	type update struct {
		ID          int64  `json:"id"`
		Title       string `json:"title"`
		Description string `json:"description"`
	}
	var changes []update
	for _, c := range order {
		row := CategoryCollection{CategoryID: c.ID, CollectionID: mapped[c.ID]}
		if row.CollectionID != 0 {
			if refresh && len(members[c.ID]) == 0 {
				clean, err := content.CleanRichHTML(c.Description)
				if err != nil {
					return nil, err
				}
				changes = append(changes, update{row.CollectionID, c.Name, clean})
			}
			err = addCollectionMembers(ctx, tx, store, row.CollectionID, members[c.ID])
		} else {
			row.Created = true
			row.CollectionID, err = createConvertedCollection(ctx, tx, store, c, members[c.ID], taken)
			if err == nil {
				err = storefronturls.RecordConversion(ctx, tx, store, storefronturls.ConversionReceipt{SourceID: source, CategoryID: c.ID, CollectionID: row.CollectionID, OriginalPath: c.Path})
			}
		}
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if len(changes) > 0 {
		raw, err := json.Marshal(changes)
		if err != nil {
			return nil, err
		}
		if err = q.RefreshImportedCollections(ctx, raw); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b CategoryCollection) int { return cmp.Compare(a.CategoryID, b.CategoryID) })
	return out, nil
}

// ImportProduct writes catalog fields and opening stock in the caller's page transaction.
func ImportProduct(ctx context.Context, tx pgx.Tx, store uuid.UUID, target int64, in ProductInput) (int64, error) {
	ctx = platformevents.WithImportContext(ctx)
	quantity := in.StockQuantity
	if target != 0 {
		in.StockQuantity = nil
	}
	product, err := applyProduct(ctx, tx, store, target, in, nil, "")
	if err != nil {
		return 0, err
	}
	if target != 0 && quantity != nil {
		total, err := sqlc.New(tx).ReadNativeStockTotal(ctx, target)
		if err != nil {
			return 0, err
		}
		if total != int64(*quantity) {
			if _, _, err = adjustInventory(ctx, tx, store, target, 0, int(total), *quantity, 0); err != nil {
				return 0, err
			}
		}
	}
	return product.ID, nil
}

type HistoricalVariant struct {
	Title, Status, SKU, Regular, Sale, StockStatus, Backorders string
	Managed                                                    bool
	Quantity                                                   *int
	SelectedOptions                                            []SelectedOptionInput
}

func ImportVariant(ctx context.Context, tx pgx.Tx, store uuid.UUID, parent, target int64, v HistoricalVariant) (int64, error) {
	ctx = platformevents.WithImportContext(ctx)
	q := sqlc.New(tx)
	if err := q.LockNativeCatalogWrites(ctx); err != nil {
		return 0, err
	}
	p, err := q.LockNativeCatalogProduct(ctx, parent)
	if err != nil {
		return 0, err
	}
	if p.ProductKind != "variable" || len(v.SelectedOptions) == 0 {
		return 0, catalogInvalid("Imported variation needs a variable product and options.")
	}
	ids, err := importedSelection(ctx, q, parent, v.SelectedOptions)
	if err != nil {
		return 0, err
	}
	// The source's status stands only for a variation that does not track stock.
	held := 0
	if v.Quantity != nil {
		held = *v.Quantity
	} else if v.Managed && target != 0 {
		total, err := q.ReadNativeStockTotal(ctx, target)
		if err != nil {
			return 0, err
		}
		held = int(total)
	}
	v.StockStatus = settledStockStatus(v.Managed, held, v.Backorders, v.StockStatus)
	id, err := q.ImportVariationFields(ctx, sqlc.ImportVariationFieldsParams{ParentID: parent, TargetID: target, Title: v.Title, Status: v.Status, Sku: v.SKU, Regular: v.Regular, Sale: v.Sale, Managed: v.Managed, StockStatus: v.StockStatus, ValueIds: ids, Backorders: v.Backorders})
	if err != nil {
		return 0, err
	}
	if v.Managed && v.Quantity != nil {
		total, err := q.ReadNativeStockTotal(ctx, id)
		if err != nil {
			return 0, err
		}
		if target == 0 || int64(*v.Quantity) != total {
			if _, _, err = adjustInventory(ctx, tx, store, parent, id, int(total), *v.Quantity, 0); err != nil {
				return 0, err
			}
		}
	}
	return id, nil
}

func ImportTerm(ctx context.Context, tx pgx.Tx, target int64, taxonomy, name, slug, description string) (int64, error) {
	q := sqlc.New(tx)
	switch taxonomy {
	case "product_tag":
		if target == 0 {
			return q.CreateAdminTag(ctx, sqlc.CreateAdminTagParams{Title: name, Slug: slug, Description: description})
		}
		return q.UpdateImportedTag(ctx, sqlc.UpdateImportedTagParams{ID: target, Name: name, Slug: slug, Description: description})
	case "product_brand":
		if target == 0 {
			return q.CreateAdminBrand(ctx, sqlc.CreateAdminBrandParams{Title: name, Slug: slug, Description: description})
		}
		return q.UpdateImportedBrand(ctx, sqlc.UpdateImportedBrandParams{ID: target, Name: name, Slug: slug, Description: description})
	}
	return 0, catalogInvalid("Unknown source taxonomy.")
}

func ImportTermAssignments(ctx context.Context, tx pgx.Tx, product int64, tags, brands []int64, options []ProductOptionInput) error {
	q := sqlc.New(tx)
	if err := q.SetImportedTagLinks(ctx, sqlc.SetImportedTagLinksParams{ProductID: product, Ids: tags}); err != nil {
		return err
	}
	if err := q.DeleteUnselectedProductBrands(ctx, sqlc.DeleteUnselectedProductBrandsParams{ProductID: product, Keep: brands}); err != nil {
		return err
	}
	if err := q.SelectProductBrands(ctx, sqlc.SelectProductBrandsParams{ProductID: product, Ids: brands}); err != nil {
		return err
	}
	return ImportOptions(ctx, tx, product, options)
}

func ImportOptions(ctx context.Context, tx pgx.Tx, product int64, options []ProductOptionInput) error {
	q := sqlc.New(tx)
	if len(options) == 0 {
		return nil
	}
	current, err := nativeProduct(ctx, q, uuid.Nil, product)
	if err != nil {
		return err
	}
	// Woo declares names, not Merqa IDs. Preserve the existing rows when
	// source positions change so selections and translation targets survive.
	for i, axis := range options {
		for _, old := range current.Options {
			if !strings.EqualFold(old.Name, axis.Name) {
				continue
			}
			options[i].ID = old.ID
			for j, v := range axis.Values {
				for _, prev := range old.Values {
					if strings.EqualFold(prev.Name, v.Name) {
						options[i].Values[j].ID = prev.ID
						break
					}
				}
			}
			break
		}
	}
	return ReplaceProductOptions(ctx, q, product, options)
}

// Imported variants can introduce a value before a full parent declaration.
// Only that case needs a catalog replacement. Ordinary rows resolve to IDs.
func importedSelection(ctx context.Context, q *sqlc.Queries, parent int64, selected []SelectedOptionInput) ([]int64, error) {
	p, err := nativeProduct(ctx, q, uuid.Nil, parent)
	if err != nil {
		return nil, err
	}
	if ids, err := resolveSelection(p.Options, selected); err == nil {
		return ids[:len(p.Options)], nil
	}
	options := make([]ProductOptionInput, len(p.Options))
	for i, axis := range p.Options {
		options[i] = ProductOptionInput{ID: axis.ID, Name: axis.Name}
		for _, v := range axis.Values {
			options[i].Values = append(options[i].Values, ProductOptionValueInput{ID: v.ID, Name: v.Name})
		}
	}
	changed := false
	for _, choice := range selected {
		if choice.Name == "" || choice.Value == "" || choice.OptionID != 0 || choice.ValueID != 0 {
			return nil, catalogInvalid("Imported variation needs a named option value.")
		}
		i := slices.IndexFunc(options, func(o ProductOptionInput) bool { return strings.EqualFold(o.Name, choice.Name) })
		if i < 0 {
			i = len(options)
			options = append(options, ProductOptionInput{Name: choice.Name})
		}
		if !slices.ContainsFunc(options[i].Values, func(v ProductOptionValueInput) bool { return strings.EqualFold(v.Name, choice.Value) }) {
			options[i].Values = append(options[i].Values, ProductOptionValueInput{Name: choice.Value})
			changed = true
		}
	}
	for _, axis := range options {
		if !slices.ContainsFunc(selected, func(s SelectedOptionInput) bool { return strings.EqualFold(s.Name, axis.Name) }) && len(axis.Values) == 1 {
			selected = append(selected, SelectedOptionInput{Name: axis.Name, Value: axis.Values[0].Name})
		}
	}
	if changed {
		if err := ReplaceProductOptions(ctx, q, parent, options); err != nil {
			return nil, err
		}
		p, err = nativeProduct(ctx, q, uuid.Nil, parent)
		if err != nil {
			return nil, err
		}
	}
	ids, err := resolveSelection(p.Options, selected)
	if err != nil {
		return nil, err
	}
	return ids[:len(p.Options)], nil
}

// ImportSpecification uses a list even for one value. A term key is the
// source-site-qualified taxonomy ID, empty for local (non-taxonomy) values.
type ImportSpecification struct {
	Name    string   `json:"name"`
	Visible bool     `json:"visible"`
	Values  []string `json:"vals"`
	Key     string   `json:"key"`
}
type ImportAttributeRef struct {
	Source        string `json:"src"`
	Name          string `json:"name"`
	Value         string `json:"val"`
	Key           string `json:"key"`
	Specification bool   `json:"-"`
}

var specSeparators = regexp.MustCompile("[^a-z0-9]+")

// Match the key allocation used by migration 30, including occupied keys
// belonging to incompatible merchant definitions.
func specificationKey(name string, used map[string]string) string {
	folded := strings.ToLower(name)
	key := strings.Trim(specSeparators.ReplaceAllString(folded, "_"), "_")
	if key != "" && key[0] < 'a' {
		key = "a_" + key
	}
	key = key[:min(64, len(key))]
	for i := 0; ; i++ {
		if old, ok := used[key]; key != "" && (!ok || old == folded) {
			used[key] = folded
			return key
		}
		seed := folded
		if i > 0 {
			seed += strconv.Itoa(i)
		}
		sum := sha256.Sum256([]byte(seed))
		key = fmt.Sprintf("attr_%x", sum[:4])
	}
}

func ImportSpecificationValues(ctx context.Context, tx pgx.Tx, run uuid.UUID, product int64, specs []ImportSpecification, refs []ImportAttributeRef, created map[int64]int64) error {
	q := sqlc.New(tx)
	if len(specs) > 0 {
		existing, err := q.ImportedSpecificationKeys(ctx)
		if err != nil {
			return err
		}
		used := map[string]string{}
		var promote []int64
		for _, d := range existing {
			if created[d.ID] == 1 {
				promote = append(promote, d.ID)
			}
			used[d.Key] = ""
			if d.Compatible {
				used[d.Key] = strings.ToLower(d.Name)
			}
		}
		keys := map[string]string{}
		for i, s := range specs {
			key := specificationKey(s.Name, used)
			specs[i].Key = key
			keys[s.Name] = key
		}
		for i, r := range refs {
			if r.Specification {
				refs[i].Key = keys[r.Name]
			}
		}
		raw, err := json.Marshal(specs)
		if err != nil {
			return err
		}
		changed, err := q.ImportSpecifications(ctx, sqlc.ImportSpecificationsParams{ProductID: product, Specs: raw, Pending: promote})
		if err != nil {
			return err
		}
		for _, d := range changed {
			created[d.ID] = d.Revision
		}
	}
	if len(refs) == 0 {
		return nil
	}
	raw, err := json.Marshal(refs)
	if err != nil {
		return err
	}
	return q.SaveAttributeReceipts(ctx, sqlc.SaveAttributeReceiptsParams{RunID: run, ProductID: product, Refs: raw})
}

func DraftImportedProduct(ctx context.Context, tx pgx.Tx, id int64) error {
	return sqlc.New(tx).DraftImportedProduct(ctx, id)
}

type AttributeTranslation struct{ Name, Locale, Value, DefinitionKey string }

var importedLocale = regexp.MustCompile("^[a-z]{2,3}(_[A-Z]{2})?$")

// Resolve IDs only from this product or the source term's durable receipts.
// No source-supplied native object ID or field can enter the translation batch.
func ImportAttributeTranslations(ctx context.Context, tx pgx.Tx, product int64, termKey string, labels []AttributeTranslation) error {
	if len(labels) == 0 {
		return nil
	}
	q := sqlc.New(tx)
	var batch []translations.ImportField
	add := func(kind string, id int64, f AttributeTranslation) {
		locale := strings.ReplaceAll(f.Locale, "-", "_")
		value := strings.TrimSpace(f.Value)
		if !importedLocale.MatchString(locale) || value == "" || len(value) > 200000 || strings.ContainsRune(value, 0) {
			return
		}
		field := "name"
		if kind == "metafield_value" {
			field = "label"
		}
		batch = append(batch, translations.ImportField{ObjectType: kind, ObjectID: id, Field: field, Locale: locale, Value: value, Source: f.Name})
	}
	if termKey != "" {
		rows, err := q.ImportedTermTargets(ctx, sqlc.ImportedTermTargetsParams{Prefix: termKey + ":", SourceValue: labels[0].Name})
		if err != nil {
			return err
		}
		for _, r := range rows {
			add(r.TargetType, r.TargetID, labels[0])
		}
	} else {
		rows, err := q.ImportedOptionNames(ctx, product)
		if err != nil {
			return err
		}
		for _, r := range rows {
			for _, f := range labels {
				if f.DefinitionKey == "" && r.Name == f.Name {
					add("product_option", r.ID, f)
				}
			}
		}
		var keys []string
		for _, l := range labels {
			if l.DefinitionKey != "" {
				keys = append(keys, l.DefinitionKey)
			}
		}
		if len(keys) > 0 {
			defs, e := q.ImportedSpecificationNames(ctx, sqlc.ImportedSpecificationNamesParams{ProductID: product, Keys: keys})
			if e != nil {
				return e
			}
			for _, d := range defs {
				for _, l := range labels {
					if l.DefinitionKey == d.Key {
						l.Name = d.Name
						add("metafield_definition", d.ID, l)
					}
				}
			}
		}
	}
	return translations.NewWriter(tx).Upsert(ctx, batch)
}
