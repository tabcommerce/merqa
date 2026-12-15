package marketpricing

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Excel workbooks (.xlsx) carry the same price list as CSV: the first sheet,
// the same columns and cell semantics (packages/contracts/catalog-price-lists.md).
// Only what a price list needs is read: text, numbers, booleans, cached formula
// results. No dates, styles or other sheets.
//
// ponytail: a bounded reader on archive/zip and encoding/xml instead of a
// spreadsheet library: every byte inflated is counted against
// maxXLSXUnpacked, so a compressed bomb is refused before it is read.

const (
	maxXLSXUnpacked = 32 << 20 // inflated bytes read from all parts together
	maxXLSXParts    = 1000     // zip entries
	maxXLSXColumns  = 100      // the CSV column limit
	// Shared strings are stored once but materialize in every cell that
	// references them: cells are capped at Excel's own limit and all cell text
	// together at the inflate budget, so a small file cannot expand in memory.
	maxXLSXCellChars = 32767
	maxXLSXCellText  = maxXLSXUnpacked
)

func badWorkbook() error {
	return invalidList("The file is not a readable Excel workbook (.xlsx). Save it from Excel, Numbers or Google Sheets as .xlsx, or as CSV UTF-8.")
}

// xlsxPackage reads parts within one shared inflation budget.
type xlsxPackage struct {
	files  map[string]*zip.File
	budget int64
}

func (p *xlsxPackage) read(name string) ([]byte, error) {
	f, ok := p.files[name]
	if !ok {
		return nil, badWorkbook()
	}
	if int64(f.UncompressedSize64) > p.budget {
		return nil, invalidList("The workbook is larger than %d MiB uncompressed. Keep only the price list sheet, or split the file.", maxXLSXUnpacked>>20)
	}
	r, err := f.Open()
	if err != nil {
		return nil, badWorkbook()
	}
	defer r.Close()
	// The declared size can lie; count what actually inflates.
	body, err := io.ReadAll(io.LimitReader(r, p.budget+1))
	if err != nil {
		return nil, badWorkbook()
	}
	if int64(len(body)) > p.budget {
		return nil, invalidList("The workbook is larger than %d MiB uncompressed. Keep only the price list sheet, or split the file.", maxXLSXUnpacked>>20)
	}
	p.budget -= int64(len(body))
	return body, nil
}

type xlsxRelationships struct {
	Items []struct {
		ID     string `xml:"Id,attr"`
		Type   string `xml:"Type,attr"`
		Target string `xml:"Target,attr"`
	} `xml:"Relationship"`
}

type xlsxWorkbook struct {
	Sheets []struct {
		RID string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
	} `xml:"sheets>sheet"`
}

// partPath resolves a relationship target of xl/workbook.xml.
func partPath(target string) string {
	if strings.HasPrefix(target, "/") {
		return path.Clean(strings.TrimPrefix(target, "/"))
	}
	return path.Clean("xl/" + target)
}

func parsePriceListXLSX(data []byte) (PriceList, error) {
	if len(data) > MaxPriceListBytes {
		return PriceList{}, invalidList("Use a workbook of at most 2 MiB.")
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(archive.File) > maxXLSXParts {
		return PriceList{}, badWorkbook()
	}
	pkg := &xlsxPackage{files: map[string]*zip.File{}, budget: maxXLSXUnpacked}
	for _, f := range archive.File {
		pkg.files[path.Clean(f.Name)] = f
	}
	body, err := pkg.read("xl/workbook.xml")
	if err != nil {
		return PriceList{}, err
	}
	var workbook xlsxWorkbook
	if xml.Unmarshal(body, &workbook) != nil || len(workbook.Sheets) == 0 {
		return PriceList{}, badWorkbook()
	}
	body, err = pkg.read("xl/_rels/workbook.xml.rels")
	if err != nil {
		return PriceList{}, err
	}
	var rels xlsxRelationships
	if xml.Unmarshal(body, &rels) != nil {
		return PriceList{}, badWorkbook()
	}
	sheetPath, stringsPath := "", ""
	for _, rel := range rels.Items {
		if rel.ID == workbook.Sheets[0].RID {
			sheetPath = partPath(rel.Target)
		}
		if strings.HasSuffix(rel.Type, "/sharedStrings") {
			stringsPath = partPath(rel.Target)
		}
	}
	if sheetPath == "" {
		return PriceList{}, badWorkbook()
	}
	shared := []string{}
	if stringsPath != "" {
		if body, err = pkg.read(stringsPath); err != nil {
			return PriceList{}, err
		}
		if shared, err = sharedStrings(body); err != nil {
			return PriceList{}, badWorkbook()
		}
	}
	body, err = pkg.read(sheetPath)
	if err != nil {
		return PriceList{}, err
	}
	header, rows, err := sheetRows(body, shared)
	if err != nil {
		return PriceList{}, err
	}
	return priceListFromTable(header, rows, false)
}

// sharedStrings joins each item's text runs; phonetic runs are not text.
func sharedStrings(body []byte) ([]string, error) {
	out := []string{}
	d := xml.NewDecoder(bytes.NewReader(body))
	var item strings.Builder
	inItem, phonetic, inText := false, 0, false
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inItem = true
				item.Reset()
			case "rPh":
				phonetic++
			case "t":
				inText = inItem && phonetic == 0
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				inItem = false
				out = append(out, item.String())
			case "rPh":
				phonetic--
			case "t":
				inText = false
			}
		case xml.CharData:
			if inText {
				item.Write(t)
			}
		}
	}
}

// columnIndex reads the letters of a cell reference such as "AB12".
func columnIndex(ref string) (int, bool) {
	n := 0
	letters := 0
	for _, r := range ref {
		if r < 'A' || r > 'Z' {
			break
		}
		n = n*26 + int(r-'A'+1)
		letters++
		if n > maxXLSXColumns {
			return n - 1, true
		}
	}
	return n - 1, letters > 0
}

// numberText writes a numeric cell the way it was typed: Excel stores binary
// floats, so 19.99 can come back as 19.989999999999998.
func numberText(v string) string {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return strings.TrimSpace(v)
	}
	if math.Abs(f) < 1e9 {
		f = math.Round(f*1e6) / 1e6
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// sheetRows streams the sheet: the first row with a value is the header, later
// rows with a value are data rows numbered by their sheet row.
func sheetRows(body []byte, shared []string) ([]string, []priceTableRow, error) {
	d := xml.NewDecoder(bytes.NewReader(body))
	var header []string
	rows := []priceTableRow{}
	var cells map[int]string
	line, next, last := 0, 0, 0
	var cellType string
	cellCol := 0
	var value strings.Builder
	inValue, inInline := false, false
	textBudget := maxXLSXCellText
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, badWorkbook()
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				cells, next = map[int]string{}, 0
				line = last + 1
				for _, a := range t.Attr {
					if a.Name.Local == "r" {
						if n, err := strconv.Atoi(a.Value); err == nil && n > 0 {
							line = n
						}
					}
				}
			case "c":
				if cells == nil {
					return nil, nil, badWorkbook()
				}
				cellType, cellCol = "", next
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "t":
						cellType = a.Value
					case "r":
						col, ok := columnIndex(a.Value)
						if !ok {
							return nil, nil, badWorkbook()
						}
						cellCol = col
					}
				}
				if cellCol >= maxXLSXColumns {
					return nil, nil, invalidList("Row %d uses more than %d columns. Keep only the price list columns.", line, maxXLSXColumns)
				}
				next = cellCol + 1
				value.Reset()
			case "v":
				inValue = true
			case "is":
				inInline = true
			case "t":
				inValue = inInline
			}
		case xml.CharData:
			if inValue {
				value.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v", "t":
				inValue = false
			case "is":
				inInline = false
			case "c":
				text := value.String()
				switch cellType {
				case "s":
					if strings.TrimSpace(text) == "" {
						break
					}
					i, err := strconv.Atoi(strings.TrimSpace(text))
					if err != nil || i < 0 || i >= len(shared) {
						return nil, nil, badWorkbook()
					}
					text = shared[i]
				case "b":
					text = map[string]string{"1": "TRUE", "0": "FALSE"}[strings.TrimSpace(text)]
				case "", "n":
					text = numberText(text)
				}
				if text != "" {
					if utf8.RuneCountInString(text) > maxXLSXCellChars {
						return nil, nil, invalidList("Row %d has a cell longer than 32,767 characters, Excel's cell limit.", line)
					}
					if textBudget -= len(text); textBudget < 0 {
						return nil, nil, invalidList("The first sheet holds more than %d MiB of cell text. Keep only the price list columns, or split the file.", maxXLSXCellText>>20)
					}
					cells[cellCol] = text
				}
			case "row":
				last = line
				if len(cells) == 0 {
					cells = nil
					continue
				}
				width := 0
				for col := range cells {
					width = max(width, col+1)
				}
				if header == nil {
					header = make([]string, width)
					for col, name := range cells {
						header[col] = name
					}
					seen := map[string]bool{}
					for _, name := range header {
						key := priceListHeader(name)
						if key == "" || seen[key] {
							return nil, nil, invalidList("Header cells in row %d must be non-empty and unique.", line)
						}
						seen[key] = true
					}
				} else {
					if width > len(header) {
						return nil, nil, invalidList("Row %d has a value in a column without a header.", line)
					}
					if len(rows) >= MaxPriceListRows {
						return nil, nil, invalidList("A price list can contain at most %d rows. Split the file.", MaxPriceListRows)
					}
					row := make([]string, len(header))
					for col, text := range cells {
						row[col] = text
					}
					rows = append(rows, priceTableRow{line: line, cells: row})
				}
				cells = nil
			}
		}
	}
	if header == nil {
		return nil, nil, invalidList("The first sheet has no header row.")
	}
	return header, rows, nil
}

// encodePriceListXLSX writes the export as a workbook with one sheet. Text is
// stored as inline strings, so a leading "=" stays text and needs no guard;
// IDs, amounts and quantities are numbers a spreadsheet can calculate with.
func encodePriceListXLSX(catalog Catalog, items []priceItem) ([]byte, error) {
	header, rows := priceListGrid(catalog, items)
	var sheet strings.Builder
	sheet.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><sheetData>`)
	writeRow := func(n int, cells []xlsxCell) {
		fmt.Fprintf(&sheet, `<row r="%d">`, n)
		for col, c := range cells {
			if c.text == "" {
				continue
			}
			ref := columnName(col) + strconv.Itoa(n)
			if c.number {
				fmt.Fprintf(&sheet, `<c r="%s"><v>%s</v></c>`, ref, c.text)
				continue
			}
			var escaped bytes.Buffer
			_ = xml.EscapeText(&escaped, []byte(c.text))
			fmt.Fprintf(&sheet, `<c r="%s" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, escaped.String())
		}
		sheet.WriteString(`</row>`)
	}
	headerCells := make([]xlsxCell, len(header))
	for i, h := range header {
		headerCells[i] = xlsxCell{text: h}
	}
	writeRow(1, headerCells)
	for i, row := range rows {
		writeRow(i+2, row)
	}
	sheet.WriteString(`</sheetData></worksheet>`)
	parts := []struct{ name, body string }{
		{"[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/></Types>`},
		{"_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Prices" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`},
		{"xl/styles.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts><fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills><borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/></cellXfs></styleSheet>`},
		{"xl/worksheets/sheet1.xml", sheet.String()},
	}
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, part := range parts {
		f, err := w.Create(part.name)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(f, part.body); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

type xlsxCell struct {
	text   string
	number bool
}

func columnName(i int) string {
	name := ""
	for i++; i > 0; i = (i - 1) / 26 {
		name = string(rune('A'+(i-1)%26)) + name
	}
	return name
}

// plainAmount is the only shape a price is exported as a number in.
var plainAmount = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,6})?$`)

// amountCell writes a stored price as a number only when it is a plain amount;
// anything else is text (guarded in CSV, an inline string in XLSX), never a formula.
func amountCell(v string) xlsxCell {
	return xlsxCell{text: v, number: plainAmount.MatchString(v)}
}

// priceListGrid is the export layout shared by CSV and XLSX.
func priceListGrid(catalog Catalog, items []priceItem) ([]string, [][]xlsxCell) {
	pairs := 3
	for _, item := range items {
		pairs = max(pairs, len(item.QuantityPrices))
	}
	header := []string{"Catalog Title", "ID", "SKU", "Product", "Variant", "Published", "Fixed Price", "Compare At"}
	for n := 1; n <= pairs; n++ {
		header = append(header, fmt.Sprintf("Quantity Break %d", n), fmt.Sprintf("Price Break %d", n))
	}
	amount := func(v *string) xlsxCell {
		if v == nil {
			return xlsxCell{}
		}
		return amountCell(*v)
	}
	rows := make([][]xlsxCell, len(items))
	for i, item := range items {
		published := "FALSE"
		if item.Included {
			published = "TRUE"
		}
		row := []xlsxCell{{text: catalog.Name}, {text: strconv.FormatInt(item.ProductID, 10), number: true}, {text: item.SKU}, {text: item.Product}, {text: item.Variant}, {text: published}, amount(item.Price), amount(item.CompareAtPrice)}
		for n := 0; n < pairs; n++ {
			if n < len(item.QuantityPrices) {
				row = append(row, xlsxCell{text: strconv.Itoa(item.QuantityPrices[n].MinimumQuantity), number: true}, amountCell(item.QuantityPrices[n].Price))
			} else {
				row = append(row, xlsxCell{}, xlsxCell{})
			}
		}
		rows[i] = row
	}
	return header, rows
}
