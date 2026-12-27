package marketpricing

import (
	"context"
	"crypto/sha256"

	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/csvdata"
)

// priceItem is a product or variant a price list names, with its catalog prices.
type priceItem struct {
	SaleItemID     uuid.UUID              `json:"-"`
	ProductID      int64                  `json:"product_id"`
	ParentID       int64                  `json:"parent_id"`
	SKU            string                 `json:"sku"`
	Product        string                 `json:"product"`
	Variant        string                 `json:"variant"`
	Type           string                 `json:"type"`
	Included       bool                   `json:"included"`
	Price          *string                `json:"price"`
	CompareAtPrice *string                `json:"compare_at_price"`
	QuantityPrices []CatalogQuantityPrice `json:"quantity_prices"`
}

func priceable(kind string) bool {
	return kind == "simple" || kind == "external" || kind == "variation"
}

func (s *Service) catalogFor(ctx context.Context, store uuid.UUID, id string) (CatalogSettings, Catalog, error) {
	settings, err := s.Catalogs(ctx, store)
	if err != nil {
		return CatalogSettings{}, Catalog{}, err
	}
	for _, c := range settings.Catalogs {
		if c.ID == id {
			return settings, c, nil
		}
	}
	return CatalogSettings{}, Catalog{}, ErrCatalogMissing
}

func (in PriceListInput) read() (PriceList, error) {
	sources := 0
	for _, given := range []bool{in.List != nil, in.CSV != "", in.XLSX != nil} {
		if given {
			sources++
		}
	}
	if sources > 1 {
		return PriceList{}, invalidList("Send one CSV file, Excel workbook or price list.")
	}
	list := PriceList{}
	if in.List != nil {
		list = *in.List
	} else if in.XLSX != nil {
		parsed, err := parsePriceListXLSX(in.XLSX)
		if err != nil {
			return PriceList{}, err
		}
		list = parsed
	} else if strings.TrimSpace(in.CSV) == "" {
		return PriceList{}, invalidList("Upload a CSV file or Excel workbook, or choose the prices to change.")
	} else {
		parsed, err := parsePriceListCSV(in.CSV)
		if err != nil {
			return PriceList{}, err
		}
		list = parsed
	}
	return list, checkPriceListShape(list)
}

// skuKey compares SKUs without regard to case or surrounding space.
func skuKey(sku string) string { return strings.ToLower(strings.TrimSpace(sku)) }

// normalizedPrice writes every stored amount in the catalog's precision,
// so "18.5" and "18.50" compare equal.
func normalizedPrice(p CatalogPrice, decimals int) CatalogPrice {
	canon := func(v *string) *string {
		if v == nil {
			return nil
		}
		if c, ok := canonicalAmount(*v, decimals); ok {
			return &c
		}
		raw := *v
		return &raw
	}
	out := CatalogPrice{ProductID: p.ProductID, Price: canon(p.Price), CompareAtPrice: canon(p.CompareAtPrice)}
	tiers := []CatalogQuantityPrice{}
	if p.QuantityPrices != nil {
		for _, t := range *p.QuantityPrices {
			tiers = append(tiers, CatalogQuantityPrice{MinimumQuantity: t.MinimumQuantity, Price: *canon(&t.Price)})
		}
	}
	out.QuantityPrices = &tiers
	return out
}

// mergedPrice applies the listed fields of a valid row to the current values.
func mergedPrice(current CatalogPrice, row PriceListRow, fields map[string]bool, decimals int) CatalogPrice {
	out := current
	canon := func(v *string) *string {
		if v == nil {
			return nil
		}
		c, _ := canonicalAmount(*v, decimals)
		return &c
	}
	if fields[PriceFieldPrice] {
		out.Price = canon(row.Price)
	}
	if fields[PriceFieldCompareAt] {
		out.CompareAtPrice = canon(row.CompareAtPrice)
	}
	if fields[PriceFieldTiers] {
		tiers := make([]CatalogQuantityPrice, len(row.QuantityPrices))
		for i, t := range row.QuantityPrices {
			tiers[i] = CatalogQuantityPrice{MinimumQuantity: t.MinimumQuantity, Price: *canon(&t.Price)}
		}
		out.QuantityPrices = &tiers
	}
	return out
}

func firstBreakIssue(p CatalogPrice, decimals int) string {
	if p.Price == nil || p.QuantityPrices == nil || len(*p.QuantityPrices) == 0 {
		return ""
	}
	base, ok := minorUnits(*p.Price, decimals)
	first, valid := minorUnits((*p.QuantityPrices)[0].Price, decimals)
	if ok && valid && first > base {
		return "The first quantity price cannot exceed the fixed price."
	}
	return ""
}

func previewPriceList(ctx context.Context, store uuid.UUID, version string, catalog Catalog, list PriceList, lookup func(context.Context, uuid.UUID, string, []int64, []string) ([]priceItem, []priceItem, error)) (PriceListResult, error) {
	fields := map[string]bool{}
	for _, f := range list.Fields {
		fields[f] = true
	}
	res := PriceListResult{Catalog: catalog.ID, Fields: list.Fields, Warnings: list.Warnings, Rows: make([]PriceListOutcome, len(list.Rows))}
	ids, skus := []int64{}, []string{}
	seenID, seenSKU := map[int64]bool{}, map[string]bool{}
	for i, row := range list.Rows {
		row.SKU = strings.TrimSpace(row.SKU)
		list.Rows[i] = row
		res.Rows[i] = PriceListOutcome{Line: row.Line, ProductID: row.ProductID, SKU: row.SKU, Issues: validatePriceRow(row, fields, catalog), Warnings: []string{}}
		switch {
		case row.ProductID > 0 && !seenID[row.ProductID]:
			seenID[row.ProductID] = true
			ids = append(ids, row.ProductID)
		case row.ProductID <= 0 && lookupSKU(row.SKU) && !seenSKU[skuKey(row.SKU)]:
			seenSKU[skuKey(row.SKU)] = true
			skus = append(skus, row.SKU)
		}
	}
	idItems, skuItems, err := lookup(ctx, store, catalog.ID, ids, skus)
	if err != nil {
		return PriceListResult{}, err
	}
	byID, bySKU := map[int64]priceItem{}, map[string][]priceItem{}
	for _, item := range idItems {
		byID[item.ProductID] = item
	}
	matched := map[int64]bool{}
	for _, item := range skuItems {
		if key := skuKey(item.SKU); seenSKU[key] && !matched[item.ProductID] {
			matched[item.ProductID] = true
			bySKU[key] = append(bySKU[key], item)
		}
	}
	firstLine := map[int64]int{}
	for i, row := range list.Rows {
		out := &res.Rows[i]
		var item *priceItem
		if row.ProductID > 0 {
			if found, ok := byID[row.ProductID]; ok {
				item = &found
			} else {
				out.Issues = append(out.Issues, fmt.Sprintf("No product or variant has ID %d.", row.ProductID))
			}
		} else if lookupSKU(row.SKU) {
			switch matches := bySKU[skuKey(row.SKU)]; len(matches) {
			case 0:
				out.Issues = append(out.Issues, fmt.Sprintf("No product or variant has SKU “%s”.", row.SKU))
			case 1:
				item = &matches[0]
			default:
				out.Issues = append(out.Issues, fmt.Sprintf("SKU “%s” belongs to more than one item; use the ID column.", row.SKU))
			}
		}
		if item != nil {
			out.saleItemID = item.SaleItemID.String()
			out.ProductID, out.SKU, out.Product, out.Variant = item.ProductID, item.SKU, item.Product, item.Variant
			switch {
			case item.Type == "variable":
				out.Issues = append(out.Issues, fmt.Sprintf("“%s” is a variable product. Price its variants instead (their IDs or SKUs).", item.Product))
			case !priceable(item.Type):
				out.Issues = append(out.Issues, fmt.Sprintf("Catalog prices apply to simple products and variants, not %s products.", item.Type))
			}
			if line, dup := firstLine[item.ProductID]; dup {
				out.Issues = append(out.Issues, fmt.Sprintf("This item already appears in row %d.", line))
			} else {
				firstLine[item.ProductID] = row.Line
			}
			if row.ProductID > 0 && row.SKU != "" && !strings.EqualFold(row.SKU, item.SKU) {
				out.Warnings = append(out.Warnings, fmt.Sprintf("SKU “%s” differs from the item's SKU “%s”; the ID was used.", row.SKU, item.SKU))
			}
			included := item.Included
			if fields[PriceFieldPublished] && row.Published != nil {
				included = *row.Published
			}
			out.IncludedBefore = item.Included
			if !included && pricing(fields) {
				out.Warnings = append(out.Warnings, "This item is not in this catalog: the price is saved, but the catalog's markets cannot buy it until it is included.")
			}
			tiers := item.QuantityPrices
			if tiers == nil {
				tiers = []CatalogQuantityPrice{}
			}
			before := CatalogPrice{ProductID: item.ProductID, Price: item.Price, CompareAtPrice: item.CompareAtPrice, QuantityPrices: &tiers}
			out.Before = &before
			if len(out.Issues) == 0 {
				current := normalizedPrice(before, catalog.CurrencyDecimals)
				after := mergedPrice(current, row, fields, catalog.CurrencyDecimals)
				if issue := firstBreakIssue(after, catalog.CurrencyDecimals); issue != "" {
					out.Issues = append(out.Issues, issue)
				}
				out.After, out.IncludedAfter = &after, &included
				out.priceChange, out.availabilityChange = !reflect.DeepEqual(current, after), included != item.Included
				if !out.priceChange && !out.availabilityChange {
					out.Status = RowUnchanged
				}
				if (fields[PriceFieldPrice] || fields[PriceFieldCompareAt]) && after.Price != nil && after.CompareAtPrice != nil {
					price, _ := minorUnits(*after.Price, catalog.CurrencyDecimals)
					compare, _ := minorUnits(*after.CompareAtPrice, catalog.CurrencyDecimals)
					if compare <= price {
						out.Warnings = append(out.Warnings, "The compare-at price is not higher than the price, so no reduction is shown.")
					}
				}
			}
		}
		switch {
		case len(out.Issues) > 0:
			out.Status, out.After, out.IncludedAfter = RowInvalid, nil, nil
			out.priceChange, out.availabilityChange = false, false
		case out.Status == "":
			out.Status = RowReady
		}
	}
	res.Summary = summarize(res.Rows)
	res.Valid = res.Summary.Invalid == 0
	res.Token = priceListToken(version+"\n"+catalog.ID, res.Rows)
	return res, nil
}

// pricing reports whether a price list changes any price (not only availability).
func pricing(fields map[string]bool) bool {
	return fields[PriceFieldPrice] || fields[PriceFieldCompareAt] || fields[PriceFieldTiers]
}

func summarize(rows []PriceListOutcome) PriceListSummary {
	out := PriceListSummary{Rows: len(rows)}
	counts := map[string]*int{RowReady: &out.Ready, RowUnchanged: &out.Unchanged, RowInvalid: &out.Invalid, RowSaved: &out.Saved, RowFailed: &out.Failed, RowUnknown: &out.Unknown, RowSkipped: &out.Skipped}
	for _, r := range rows {
		*counts[r.Status]++
	}
	return out
}

// priceListToken binds an apply to exactly the preview the merchant saw: the
// catalog version and every row's current and resulting values.
func priceListToken(version string, rows []PriceListOutcome) string {
	type entry struct {
		SaleItemID string        `json:"item"`
		Line       int           `json:"l"`
		ProductID  int64         `json:"p"`
		Status     string        `json:"s"`
		Before     *CatalogPrice `json:"b"`
		After      *CatalogPrice `json:"a"`
		InBefore   bool          `json:"ib"`
		InAfter    *bool         `json:"ia"`
	}
	entries := make([]entry, len(rows))
	for i, r := range rows {
		entries[i] = entry{r.saleItemID, r.Line, r.ProductID, r.Status, r.Before, r.After, r.IncludedBefore, r.IncludedAfter}
	}
	body, _ := json.Marshal(entries)
	sum := sha256.Sum256(append([]byte(version+"\n"), body...))
	return hex.EncodeToString(sum[:])
}

func (s *Service) PreviewCatalogPriceList(ctx context.Context, store uuid.UUID, catalogID string, in PriceListInput) (PriceListResult, error) {
	return s.pgCatalogPriceList(ctx, store, catalogID, in, "")
}

// ApplyCatalogPriceList re-runs the preview and writes its changed rows in the
// same transaction: all of them, or none.
func (s *Service) ApplyCatalogPriceList(ctx context.Context, a audit.Actor, catalogID string, in PriceListInput, token string) (PriceListResult, error) {
	out, err := s.pgCatalogPriceList(ctx, a.StoreID, catalogID, in, token)
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "catalog_prices.import", ResourceType: "catalog", ResourceID: catalogID, After: out.Summary}, err)
	return out, err
}

// ExportCatalogPriceList is not served: the catalog editor reads and prices
// items by id.
func (s *Service) ExportCatalogPriceList(ctx context.Context, store uuid.UUID, catalogID, scope, format string) (PriceListExport, error) {
	return PriceListExport{}, ErrCatalogLegacyRoute
}

func encodePriceListCSV(catalog Catalog, items []priceItem) (string, error) {
	header, rows := priceListGrid(catalog, items)
	var b strings.Builder
	// The byte-order mark makes Excel read UTF-8; the marker allows restoring guarded cells.
	b.WriteString("\ufeff" + priceListMarker + "\n")
	w := csv.NewWriter(&b)
	if err := w.Write(header); err != nil {
		return "", err
	}
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, c := range row {
			if c.number {
				cells[i] = c.text
			} else {
				cells[i] = csvdata.SpreadsheetCell(c.text)
			}
		}
		if err := w.Write(cells); err != nil {
			return "", err
		}
	}
	w.Flush()
	return b.String(), w.Error()
}
