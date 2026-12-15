package products

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/csvdata"
)

const csvMarker = "#merqa-products-v2\n"
const legacyCSVMarker = "#merqa-products-v1\n"

var csvFields = []string{"id", "name", "sku", "status", "regular_price", "sale_price", "online_store", "vendor", "product_type", "virtual", "weight", "tax_status", "slug", "seo_title", "seo_description"}
var priceCell = regexp.MustCompile(`^(\d+(\.\d{1,6})?)?$`)
var slugCell = regexp.MustCompile(`^[a-z0-9-]*$`)
var decimalCell = regexp.MustCompile(`^(\d+(\.\d+)?)?$`)
var ErrCSVInvalid = errors.New("CSV contains invalid rows or unsupported columns; review the preview before importing")

type CSVRow struct {
	Line    int          `json:"line"`
	ID      int64        `json:"id"`
	Product ProductInput `json:"product"`
	Issues  []string     `json:"issues"`
}
type CSVPreview struct {
	Valid   bool     `json:"valid"`
	Columns []string `json:"columns"`
	Rows    []CSVRow `json:"rows"`
}
type CSVOutcome struct {
	Line    int    `json:"line"`
	ID      int64  `json:"id"`
	Status  string `json:"status" enum:"saved,failed,unknown"`
	Message string `json:"message"`
}

func PreviewCSV(text string) (CSVPreview, error) {
	text = strings.TrimPrefix(text, "\ufeff")
	marker, _, _ := strings.Cut(text, "\n")
	marker = strings.TrimSuffix(marker, "\r")
	modern := marker == strings.TrimSpace(csvMarker)
	own := modern || marker == strings.TrimSpace(legacyCSVMarker)
	if own {
		text = text[strings.IndexByte(text, '\n')+1:]
	}
	table, err := csvdata.Read(text, 100, 1<<20)
	if err != nil {
		return CSVPreview{}, fmt.Errorf("%w: %v", ErrCSVInvalid, err)
	}
	allowed := map[string]bool{"catalog_visibility": true, "featured": true}
	for _, f := range csvFields {
		allowed[f] = true
	}
	for _, f := range table.Header {
		if !allowed[f] {
			return CSVPreview{}, fmt.Errorf("%w: unsupported column %s", ErrCSVInvalid, f)
		}
	}
	columns := map[string]bool{}
	for _, field := range table.Header {
		columns[field] = true
		if oneOf(field, "online_store", "vendor", "product_type") {
			modern = true
		}
	}
	// Unmarked native files remain compatible, including draft-only updates.
	if !own {
		for _, cells := range table.Rows {
			for j, field := range table.Header {
				if field == "status" && oneOf(cells[j], "active", "archived") {
					modern = true
				}
			}
		}
	}
	if modern && (columns["status"] != columns["online_store"] || columns["catalog_visibility"] || columns["featured"]) {
		return CSVPreview{}, fmt.Errorf("%w: use status and online_store together, without legacy visibility or featured columns", ErrCSVInvalid)
	}
	out := CSVPreview{Valid: len(table.Rows) > 0, Columns: table.Header, Rows: []CSVRow{}}
	seen := map[int64]bool{}
	for i, cells := range table.Rows {
		row := CSVRow{Line: i + 2, Issues: []string{}}
		patch := map[string]any{}
		publication := ProductPublication{}
		for j, value := range cells {
			if own {
				value = csvdata.RestoreCell(value)
			}
			field := table.Header[j]
			if len(value) > 5000 {
				row.Issues = append(row.Issues, field+" is too long")
				continue
			}
			if field == "id" {
				if value != "" {
					id, e := strconv.ParseInt(value, 10, 64)
					if e != nil || id < 1 {
						row.Issues = append(row.Issues, "id must be blank or a positive integer")
					} else {
						row.ID = id
					}
				}
				continue
			}
			valid := true
			switch field {
			case "regular_price", "sale_price":
				valid = priceCell.MatchString(value)
			case "slug":
				valid = slugCell.MatchString(value) && utf8.RuneCountInString(value) <= 200
			case "sku":
				valid = utf8.RuneCountInString(value) <= 100
			case "seo_title":
				valid = utf8.RuneCountInString(value) <= 200
			case "seo_description":
				valid = utf8.RuneCountInString(value) <= 500
			case "weight":
				valid = decimalCell.MatchString(value)
			case "featured", "virtual":
				valid = value == "true" || value == "false"
				patch[field] = value == "true"
			case "status":
				if modern {
					valid = oneOf(value, "active", "draft", "archived")
					publication.Status = value
				} else {
					valid = oneOf(value, "publish", "draft", "pending", "private")
				}
			case "online_store":
				valid = value == "true" || value == "false"
				publication.OnlineStore = value == "true"
			case "vendor", "product_type":
				value = strings.TrimSpace(value)
				valid = utf8.RuneCountInString(value) <= 200
			case "catalog_visibility":
				valid = oneOf(value, "visible", "catalog", "search", "hidden")
			case "tax_status":
				valid = oneOf(value, "taxable", "shipping", "none")
			case "name":
				valid = strings.TrimSpace(value) != "" && utf8.RuneCountInString(value) <= 200
			}
			if !valid {
				row.Issues = append(row.Issues, "Invalid "+field)
			}
			if field != "featured" && field != "virtual" && field != "online_store" && !(modern && field == "status") {
				patch[field] = value
			}
		}
		if modern && columns["status"] {
			patch["publication"] = publication
		}
		if row.ID > 0 {
			if seen[row.ID] {
				row.Issues = append(row.Issues, "Duplicate product ID")
			}
			seen[row.ID] = true
		} else {
			if name, _ := patch["name"].(string); strings.TrimSpace(name) == "" {
				row.Issues = append(row.Issues, "New products require a name")
			}
			if modern {
				if !columns["status"] {
					patch["publication"] = ProductPublication{Status: "draft", OnlineStore: true}
				}
			} else if _, ok := patch["status"]; !ok {
				patch["status"] = "draft"
			}
		}
		if len(patch) == 0 {
			row.Issues = append(row.Issues, "No editable fields")
		}
		encoded, _ := json.Marshal(patch)
		_ = json.Unmarshal(encoded, &row.Product)
		if len(row.Issues) > 0 {
			out.Valid = false
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}
func oneOf(value string, choices ...string) bool {
	for _, choice := range choices {
		if choice == value {
			return true
		}
	}
	return false
}
func ExportCSV(rows []Product) (string, error) {
	var b strings.Builder
	b.WriteString(csvMarker)
	w := csv.NewWriter(&b)
	if err := w.Write(csvFields); err != nil {
		return "", err
	}
	for _, p := range rows {
		encoded, _ := json.Marshal(p)
		var values map[string]any
		_ = json.Unmarshal(encoded, &values)
		publication := p.Publication
		if publication.Status == "" {
			publication = ProductPublication{Status: "draft", OnlineStore: true}
			if p.Status == "publish" {
				publication.Status = "active"
			}
		}
		values["status"] = publication.Status
		values["online_store"] = publication.OnlineStore
		cells := make([]string, len(csvFields))
		for i, f := range csvFields {
			if f == "id" {
				cells[i] = strconv.FormatInt(p.ID, 10)
			} else {
				cells[i] = csvdata.SpreadsheetCell(fmt.Sprint(values[f]))
			}
		}
		if err := w.Write(cells); err != nil {
			return "", err
		}
	}
	w.Flush()
	return b.String(), w.Error()
}
func (s *Service) ApplyCSV(ctx context.Context, actor audit.Actor, key, text string) ([]CSVOutcome, error) {
	if _, err := uuid.Parse(key); err != nil {
		return nil, ErrCSVInvalid
	}
	preview, err := PreviewCSV(text)
	if err != nil {
		return nil, err
	}
	if !preview.Valid {
		return nil, ErrCSVInvalid
	}
	var outcomes []CSVOutcome
	var rowError error
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		var written []int64
		q := sqlc.New(tx)
		receipt := command.Receipt{Store: actor.StoreID, Operation: "admin.product.csv_import", Key: key}
		replay, err := receipt.Claim(ctx, q, text, &outcomes)
		if err != nil || replay {
			return err
		}
		if err = q.LockNativeCatalogWrites(ctx); err != nil {
			return err
		}
		for _, row := range preview.Rows {
			result := CSVOutcome{ID: row.ID, Line: row.Line, Status: "saved"}
			err := pgx.BeginFunc(ctx, tx, func(child pgx.Tx) error {
				out, err := applyProduct(ctx, child, actor.StoreID, row.ID, row.Product, nil, "")
				if err == nil {
					result.ID = out.ID
				}
				return err
			})
			if err != nil {
				rowError = err
				result.Status = "failed"
				result.Message = err.Error()
			} else {
				written = append(written, result.ID)
			}
			outcomes = append(outcomes, result)
		}
		if err := content.RecomputeProductMemberships(ctx, tx, actor.StoreID, written...); err != nil {
			return err
		}
		return receipt.Finish(ctx, q, int64(preview.Rows[0].Line), 1, outcomes)
	})
	if err != nil {
		return nil, err
	}
	s.deps.Audit.Record(ctx, actor, audit.Write{Action: "product.csv_import", ResourceType: "product", ResourceID: key, Request: map[string]any{"operation_key": key, "rows": len(outcomes)}, After: map[string]any{"results": outcomes}}, rowError)
	return outcomes, nil
}
