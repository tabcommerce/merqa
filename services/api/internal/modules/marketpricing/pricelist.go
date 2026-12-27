package marketpricing

import (
	"errors"
	"fmt"
	"github.com/google/uuid"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"tabcommerce.io/platform/csvdata"
)

// A price list changes many catalog prices at once: CSV import and the bulk
// price editor both build one and share its validation, preview and apply
// (packages/contracts/catalog-price-lists.md).

const (
	PriceFieldPrice     = "price"
	PriceFieldCompareAt = "compare_at_price"
	PriceFieldTiers     = "quantity_prices"
	// PriceFieldPublished includes (true) or excludes (false) the row's item; a row without a value keeps it.
	PriceFieldPublished = "published"

	// ponytail: one request carries the whole list. Larger catalogs export
	// fixed prices only or split files; upgrade path is a paged export and a
	// resumable apply.
	MaxPriceListRows  = 5000
	MaxPriceListBytes = 2 << 20
	maxQuantityTiers  = 20
	priceListMarker   = "#merqa-catalog-prices-v1"
	// maxSKULength is the longest SKU a price list row may name.
	maxSKULength = 100
)

// lookupSKU reports whether a SKU can be looked up.
func lookupSKU(sku string) bool {
	sku = strings.TrimSpace(sku)
	return sku != "" && utf8.RuneCountInString(sku) <= maxSKULength
}

// PriceListRow is one priceable item: a simple or external product, or a
// variation. ProductID wins over SKU. Fields not listed in the price list are
// ignored; a listed nil (or empty tiers) clears the value.
type PriceListRow struct {
	SaleItemID           uuid.UUID
	ExpectedPriceVersion string
	Line                 int
	ProductID            int64
	SKU                  string
	Catalog              string
	Price                *string
	CompareAtPrice       *string
	QuantityPrices       []CatalogQuantityPrice
	// Published includes or excludes the item (a variant row only that variant); nil keeps it as it is.
	Published *bool
	// Issues are problems found while reading the row's cells.
	Issues []string
}

type PriceList struct {
	Fields   []string
	Rows     []PriceListRow
	Warnings []string
}

// PriceListInput is exactly one of a CSV file, an Excel workbook (.xlsx) or
// an already structured list (bulk edit).
type PriceListInput struct {
	ExpectedVersion string
	RequestKey      uuid.UUID
	CSV             string
	XLSX            []byte
	List            *PriceList
}

func (in PriceListInput) source() string {
	switch {
	case in.List != nil:
		return "bulk"
	case in.XLSX != nil:
		return "xlsx"
	}
	return "csv"
}

type PriceListSummary struct {
	Rows      int `json:"rows"`
	Ready     int `json:"ready"`
	Unchanged int `json:"unchanged"`
	Invalid   int `json:"invalid"`
	Saved     int `json:"saved"`
	Failed    int `json:"failed"`
	Unknown   int `json:"unknown"`
	Skipped   int `json:"skipped"`
}

const (
	RowReady     = "ready"
	RowUnchanged = "unchanged"
	RowInvalid   = "invalid"
	RowSaved     = "saved"
	RowFailed    = "failed"
	RowUnknown   = "unknown"
	RowSkipped   = "skipped"
)

type PriceListOutcome struct {
	Line      int
	ProductID int64
	SKU       string
	Product   string
	Variant   string
	Status    string
	Issues    []string
	Warnings  []string
	Message   string
	Before    *CatalogPrice
	After     *CatalogPrice
	// IncludedBefore is whether the item is in the catalog now; IncludedAfter after the row (nil for an invalid row).
	IncludedBefore bool
	IncludedAfter  *bool
	// What applying the row writes.
	saleItemID                      string
	priceChange, availabilityChange bool
}

type PriceListResult struct {
	Catalog  string
	Valid    bool
	Token    string
	Fields   []string
	Warnings []string
	Summary  PriceListSummary
	Rows     []PriceListOutcome
}

type PriceListExport struct {
	Format   string
	CSV      string
	XLSX     []byte
	Rows     int
	Filename string
}

// PriceListError is a price list the merchant must fix; nothing was written.
type PriceListError struct{ Message string }

func (e *PriceListError) Error() string { return e.Message }

var (
	// ErrPriceListStale: prices or catalog settings changed since the
	// preview the merchant confirmed; nothing was written.
	ErrPriceListStale = errors.New("catalog prices changed since the preview")
	ErrCatalogMissing = errors.New("catalog not found")
)

func invalidList(format string, args ...any) error {
	return &PriceListError{Message: fmt.Sprintf(format, args...)}
}

var priceFieldOrder = []string{PriceFieldPrice, PriceFieldCompareAt, PriceFieldTiers, PriceFieldPublished}

// checkPriceListShape is the list-level half of validation; rows are checked
// one by one so the preview can show every problem.
func checkPriceListShape(list PriceList) error {
	if len(list.Fields) == 0 || len(list.Fields) > len(priceFieldOrder) {
		return invalidList("Choose at least one of fixed price, compare-at price, quantity prices or published to change.")
	}
	seen := map[string]bool{}
	for _, f := range list.Fields {
		if !slices.Contains(priceFieldOrder, f) || seen[f] {
			return invalidList("Unknown or repeated price list field %q.", f)
		}
		seen[f] = true
	}
	if len(list.Rows) == 0 {
		return invalidList("The price list has no rows.")
	}
	if len(list.Rows) > MaxPriceListRows {
		return invalidList("A price list can contain at most %d rows. Split the file.", MaxPriceListRows)
	}
	return nil
}

// minorUnits reads a decimal amount in the catalog's precision: digits only,
// at most 12 before and `decimals` after the point.
func minorUnits(value string, decimals int) (int64, bool) {
	whole, fraction, dotted := strings.Cut(value, ".")
	if whole == "" || len(whole) > 12 || (dotted && (fraction == "" || len(fraction) > decimals)) || strings.Trim(whole+fraction, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.ParseInt(whole+fraction+strings.Repeat("0", decimals-len(fraction)), 10, 64)
	return n, err == nil
}

// canonicalAmount writes an amount with exactly the catalog's decimals.
func canonicalAmount(value string, decimals int) (string, bool) {
	n, ok := minorUnits(value, decimals)
	if !ok {
		return "", false
	}
	return formatMinor(n, decimals), true
}

func formatMinor(n int64, decimals int) string {
	text := strconv.FormatInt(n, 10)
	if decimals == 0 {
		return text
	}
	if len(text) <= decimals {
		text = strings.Repeat("0", decimals-len(text)+1) + text
	}
	return text[:len(text)-decimals] + "." + text[len(text)-decimals:]
}

func amountProblem(label string, decimals int) string {
	if decimals == 0 {
		return label + ": enter a whole amount of 0 or more, without currency symbols or separators."
	}
	return fmt.Sprintf("%s: enter an amount of 0 or more with up to %d decimals, without currency symbols or separators.", label, decimals)
}

// validatePriceRow is the single rule set for catalog prices and price
// breaks, shared by CSV import and bulk edit.
func validatePriceRow(row PriceListRow, fields map[string]bool, catalog Catalog) []string {
	issues := append([]string{}, row.Issues...)
	if row.ProductID <= 0 && strings.TrimSpace(row.SKU) == "" {
		issues = append(issues, "Add an ID or a SKU to say which product or variant this row prices.")
	}
	if row.ProductID <= 0 && !lookupSKU(row.SKU) && strings.TrimSpace(row.SKU) != "" {
		issues = append(issues, fmt.Sprintf("SKU is longer than %d characters; use the ID column.", maxSKULength))
	}
	if name := strings.TrimSpace(row.Catalog); name != "" && name != catalog.ID && !strings.EqualFold(name, strings.TrimSpace(catalog.Name)) {
		issues = append(issues, fmt.Sprintf("This row is for catalog “%s”, not “%s”.", name, catalog.Name))
	}
	decimals := catalog.CurrencyDecimals
	if fields[PriceFieldPrice] && row.Price != nil {
		if _, ok := minorUnits(*row.Price, decimals); !ok {
			issues = append(issues, amountProblem("Fixed price", decimals))
		}
	}
	if fields[PriceFieldCompareAt] && row.CompareAtPrice != nil {
		if _, ok := minorUnits(*row.CompareAtPrice, decimals); !ok {
			issues = append(issues, amountProblem("Compare-at price", decimals))
		}
	}
	if fields[PriceFieldTiers] {
		if len(row.QuantityPrices) > maxQuantityTiers {
			issues = append(issues, fmt.Sprintf("Use at most %d price breaks.", maxQuantityTiers))
		}
		quantity, price, priceText := 1, int64(-1), ""
		for i, tier := range row.QuantityPrices {
			label := fmt.Sprintf("Price break %d", i+1)
			if tier.MinimumQuantity < 2 || tier.MinimumQuantity > 999 {
				issues = append(issues, label+": enter a whole minimum quantity from 2 to 999.")
			} else if tier.MinimumQuantity <= quantity {
				issues = append(issues, fmt.Sprintf("%s: the minimum quantity must be more than %d.", label, quantity))
			}
			quantity = max(quantity, tier.MinimumQuantity)
			amount, ok := minorUnits(tier.Price, decimals)
			switch {
			case !ok:
				issues = append(issues, amountProblem(label+" unit price", decimals))
			case price >= 0 && amount > price:
				issues = append(issues, fmt.Sprintf("%s: the unit price must not be more than %s.", label, priceText))
			default:
				price, priceText = amount, tier.Price
			}
		}
	}
	return issues
}

var breakColumn = regexp.MustCompile(`^(quantity|price) break ([0-9]{1,3})$`)
var priceListColumns = map[string]string{
	"catalog title": "catalog", "catalog": "catalog",
	"id": "id", "sku": "sku", "variant sku": "sku",
	"product": "info", "product title": "info", "variant": "info", "variant title": "info",
	"fixed price": "price", "price": "price",
	"compare at": "compare", "compare at price": "compare",
	"published": "published",
}

// Shopify catalog columns this store has no equivalent for: accepted so a
// Shopify export imports by SKU, and reported as ignored.
var ignoredShopifyColumns = []string{"handle", "option1 name", "option1 value", "option2 name", "option2 value", "option3 name", "option3 value", "quantity increment", "minimum order quantity", "maximum order quantity"}

func priceListHeader(name string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("_", " ", "-", " ").Replace(strings.ToLower(name))), " ")
}

// parsePriceListCSV reads a catalog price list file. Columns present decide
// the fields it changes; a blank cell in a present column clears that value.
func parsePriceListCSV(text string) (PriceList, error) {
	if len(text) > MaxPriceListBytes || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return PriceList{}, invalidList("Use a UTF-8 CSV file of at most 2 MiB. In Excel, save as “CSV UTF-8”.")
	}
	text = strings.TrimPrefix(text, "\ufeff")
	first, rest, _ := strings.Cut(text, "\n")
	marked := strings.TrimRight(strings.TrimSpace(first), ",") == priceListMarker
	headerLine := 1
	if marked {
		text, headerLine = rest, 2
	}
	table, err := csvdata.Read(text, MaxPriceListRows, MaxPriceListBytes)
	if err != nil {
		return PriceList{}, invalidList("The file could not be read as CSV: %v.", err)
	}
	rows := make([]priceTableRow, len(table.Rows))
	for r, cells := range table.Rows {
		rows[r] = priceTableRow{line: r + headerLine + 1, cells: cells}
	}
	return priceListFromTable(table.Header, rows, marked)
}

// priceTableRow is one data row of a CSV file or of a workbook's first sheet.
type priceTableRow struct {
	line  int
	cells []string
}

// priceListFromTable maps columns to fields and cells to rows, the same way for
// CSV and XLSX. Guarded cells are restored only for a marked CSV export.
func priceListFromTable(header []string, rows []priceTableRow, marked bool) (PriceList, error) {
	kinds := make([]string, len(header))
	breaks := map[int][2]int{} // break number -> column index of quantity, price (+1, 0 = absent)
	seen := map[string]bool{}
	ignored := []string{}
	for i, raw := range header {
		name := priceListHeader(raw)
		kind, known := priceListColumns[name]
		switch {
		case known:
		case slices.Contains(ignoredShopifyColumns, name):
			kind = "ignored"
			ignored = append(ignored, name)
		case breakColumn.MatchString(name):
			m := breakColumn.FindStringSubmatch(name)
			n, _ := strconv.Atoi(m[2])
			if n < 1 || n > maxQuantityTiers {
				return PriceList{}, invalidList("Price breaks are numbered 1 to %d; column %q is not supported.", maxQuantityTiers, raw)
			}
			pair := breaks[n]
			if m[1] == "quantity" {
				pair[0] = i + 1
			} else {
				pair[1] = i + 1
			}
			breaks[n] = pair
			kind = m[1] + " break " + m[2]
		default:
			return PriceList{}, invalidList("Column %q is not supported. Use Catalog Title, ID, SKU, Product, Variant, Published, Fixed Price, Compare At and Quantity Break N / Price Break N.", raw)
		}
		if kind != "info" && kind != "ignored" {
			if seen[kind] {
				return PriceList{}, invalidList("Column %q repeats another column.", raw)
			}
			seen[kind] = true
		}
		kinds[i] = kind
	}
	numbers := []int{}
	for n, pair := range breaks {
		if pair[0] == 0 || pair[1] == 0 {
			return PriceList{}, invalidList("Quantity Break %d and Price Break %d must both be columns.", n, n)
		}
		numbers = append(numbers, n)
	}
	slices.Sort(numbers)
	if !seen["id"] && !seen["sku"] {
		return PriceList{}, invalidList("Add an ID or SKU column to say which products and variants each row prices.")
	}
	list := PriceList{}
	for _, f := range priceFieldOrder {
		if (f == PriceFieldPrice && seen["price"]) || (f == PriceFieldCompareAt && seen["compare"]) || (f == PriceFieldTiers && len(numbers) > 0) || (f == PriceFieldPublished && seen["published"]) {
			list.Fields = append(list.Fields, f)
		}
	}
	if len(list.Fields) == 0 {
		return PriceList{}, invalidList("Add a Published, Fixed Price, Compare At or Quantity Break / Price Break column.")
	}
	if len(ignored) > 0 {
		list.Warnings = append(list.Warnings, "Ignored columns this store does not use: "+strings.Join(ignored, ", ")+".")
	}
	for _, tableRow := range rows {
		cells := tableRow.cells
		if strings.TrimSpace(strings.Join(cells, "")) == "" {
			continue
		}
		row := PriceListRow{Line: tableRow.line}
		cell := func(i int) string {
			value := strings.TrimSpace(cells[i])
			if marked {
				value = csvdata.RestoreCell(value)
			}
			return value
		}
		for i, kind := range kinds {
			value := cell(i)
			switch kind {
			case "catalog":
				row.Catalog = value
			case "sku":
				row.SKU = value
			case "id":
				if value != "" {
					id, err := strconv.ParseInt(value, 10, 64)
					if err != nil || id < 1 {
						row.Issues = append(row.Issues, "ID must be a positive whole number.")
					} else {
						row.ProductID = id
					}
				}
			case "price":
				if value != "" {
					row.Price = &value
				}
			case "compare":
				if value != "" {
					row.CompareAtPrice = &value
				}
			case "published":
				switch strings.ToUpper(value) {
				case "":
				case "TRUE", "FALSE":
					included := strings.EqualFold(value, "TRUE")
					row.Published = &included
				default:
					row.Issues = append(row.Issues, "Published: enter TRUE or FALSE, or leave it blank to keep the item as it is.")
				}
			}
		}
		if len(numbers) > 0 {
			row.QuantityPrices = []CatalogQuantityPrice{}
			for _, n := range numbers {
				quantity, price := cell(breaks[n][0]-1), cell(breaks[n][1]-1)
				if quantity == "" && price == "" {
					continue
				}
				if quantity == "" || price == "" {
					row.Issues = append(row.Issues, fmt.Sprintf("Price break %d needs both a quantity and a price.", n))
					continue
				}
				q, err := strconv.Atoi(quantity)
				if err != nil {
					row.Issues = append(row.Issues, fmt.Sprintf("Quantity Break %d must be a whole number.", n))
					continue
				}
				row.QuantityPrices = append(row.QuantityPrices, CatalogQuantityPrice{MinimumQuantity: q, Price: price})
			}
		}
		list.Rows = append(list.Rows, row)
	}
	if len(list.Rows) == 0 {
		return PriceList{}, invalidList("The file has no rows.")
	}
	return list, nil
}
