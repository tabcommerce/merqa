package marketpricing

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// xlsxFile builds a workbook package from raw parts, the way Excel lays them out.
func xlsxFile(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range parts {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const xlsxNS = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`

func excelParts(sheet string) map[string]string {
	return map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`,
		"xl/workbook.xml":     `<?xml version="1.0" encoding="UTF-8"?><workbook ` + xlsxNS + `><sheets><sheet name="Prices" sheetId="1" r:id="rId3"/><sheet name="Notes" sheetId="2" r:id="rId4"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId4" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
			`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="/xl/worksheets/sheet2.xml"/>` +
			`<Relationship Id="rId9" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/></Relationships>`,
		"xl/sharedStrings.xml": `<?xml version="1.0" encoding="UTF-8"?><sst ` + xlsxNS + ` count="7" uniqueCount="7">` +
			`<si><t>Catalog Title</t></si><si><t>ID</t></si><si><t>SKU</t></si><si><t>Fixed Price</t></si><si><t>Compare At</t></si>` +
			`<si><r><t xml:space="preserve">Price </t></r><r><rPr><b/></rPr><t>Break 1</t></r><rPh><t>ignored</t></rPh></si><si><t>Wholesale</t></si><si><t>TEE-M</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?><worksheet ` + xlsxNS + `><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>Not the first sheet</t></is></c></row></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml": `<?xml version="1.0" encoding="UTF-8"?><worksheet ` + xlsxNS + `><sheetData>` + sheet + `</sheetData></worksheet>`,
	}
}

const excelHeader = `<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" t="s"><v>2</v></c><c r="D1" t="s"><v>3</v></c><c r="E1" t="s"><v>4</v></c><c r="F1" t="inlineStr"><is><t>Quantity Break 1</t></is></c><c r="G1" t="s"><v>5</v></c></row>`

func TestParsePriceListXLSX(t *testing.T) {
	data := xlsxFile(t, excelParts(excelHeader+
		`<row r="2"><c r="A2" t="s"><v>6</v></c><c r="B2"><v>22</v></c><c r="C2" t="s"><v>7</v></c><c r="D2" s="3"><v>18</v></c><c r="E2"><f>D2*1.5</f><v>27</v></c><c r="F2"><v>10</v></c><c r="G2"><v>16.5</v></c></row>`+
		`<row r="3"><c r="A3" t="s"/></row>`+
		`<row r="4"><c r="B4" t="n"><v>21</v></c><c r="C4" t="str"><f>"TEE-"&amp;"S"</f><v>TEE-S</v></c><c r="D4"><v>19.989999999999998</v></c></row>`))
	list, err := parsePriceListXLSX(data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(list.Fields, []string{PriceFieldPrice, PriceFieldCompareAt, PriceFieldTiers}) || len(list.Rows) != 2 {
		t.Fatalf("list %+v", list)
	}
	first, second := list.Rows[0], list.Rows[1]
	if first.Line != 2 || first.ProductID != 22 || first.SKU != "TEE-M" || first.Catalog != "Wholesale" || *first.Price != "18" || *first.CompareAtPrice != "27" ||
		!reflect.DeepEqual(first.QuantityPrices, []CatalogQuantityPrice{{10, "16.5"}}) || len(first.Issues) != 0 {
		t.Fatalf("first row %+v", first)
	}
	// Sheet row numbers are the lines; a blank row is skipped; missing cells are blank and clear.
	if second.Line != 4 || second.ProductID != 21 || second.SKU != "TEE-S" || *second.Price != "19.99" || second.CompareAtPrice != nil || second.QuantityPrices == nil || len(second.QuantityPrices) != 0 {
		t.Fatalf("second row %+v", second)
	}
	t.Run("absent columns keep values, Shopify columns are ignored", func(t *testing.T) {
		list, err := parsePriceListXLSX(xlsxFile(t, excelParts(`<row r="1"><c r="A1" t="inlineStr"><is><t>SKU</t></is></c><c r="B1" t="inlineStr"><is><t>Handle</t></is></c><c r="C1" t="inlineStr"><is><t>Compare At</t></is></c></row><row r="2"><c r="A2" t="inlineStr"><is><t>MUG</t></is></c><c r="C2"><v>9</v></c></row>`)))
		if err != nil || !reflect.DeepEqual(list.Fields, []string{PriceFieldCompareAt}) || len(list.Warnings) != 1 || list.Rows[0].SKU != "MUG" {
			t.Fatalf("%+v %v", list, err)
		}
	})
}

func TestPriceListXLSXRejectsMalformedAndOversizedFiles(t *testing.T) {
	bomb := excelParts(excelHeader)
	bomb["xl/worksheets/sheet2.xml"] = `<?xml version="1.0"?><worksheet ` + xlsxNS + `><sheetData>` + excelHeader + strings.Repeat(" ", maxXLSXUnpacked) + `</sheetData></worksheet>`
	wide := excelParts(excelHeader + `<row r="2"><c r="B2"><v>1</v></c><c r="CW2"><v>1</v></c></row>`)
	missing := excelParts(excelHeader)
	delete(missing, "xl/workbook.xml")
	badString := excelParts(excelHeader + `<row r="2"><c r="B2" t="s"><v>99</v></c></row>`)
	headless := excelParts(excelHeader + `<row r="2"><c r="B2"><v>1</v></c><c r="K2"><v>1</v></c></row>`)
	var many strings.Builder
	for r := 2; r <= MaxPriceListRows+2; r++ {
		fmt.Fprintf(&many, `<row r="%d"><c r="B%d"><v>%d</v></c><c r="D%d"><v>1</v></c></row>`, r, r, r, r)
	}
	// Shared-string amplification: one long shared string compresses to almost
	// nothing but every cell referencing it would materialize it again.
	amplified := func(chars, rows int) []byte {
		parts := excelParts(excelHeader)
		parts["xl/sharedStrings.xml"] = strings.Replace(parts["xl/sharedStrings.xml"], `</sst>`, `<si><t>`+strings.Repeat("x", chars)+`</t></si></sst>`, 1)
		var sheet strings.Builder
		for r := 2; r < rows+2; r++ {
			fmt.Fprintf(&sheet, `<row r="%d"><c r="B%d"><v>%d</v></c><c r="C%d" t="s"><v>8</v></c></row>`, r, r, r, r)
		}
		parts["xl/worksheets/sheet2.xml"] = `<?xml version="1.0"?><worksheet ` + xlsxNS + `><sheetData>` + excelHeader + sheet.String() + `</sheetData></worksheet>`
		return xlsxFile(t, parts)
	}
	huge := make([]byte, MaxPriceListBytes+1)
	_, _ = rand.Read(huge)
	cases := map[string]struct {
		data []byte
		want string
	}{
		"not a workbook":          {[]byte("ID,Fixed Price\n1,2\n"), "Excel"},
		"no workbook part":        {xlsxFile(t, missing), "Excel"},
		"zip bomb":                {xlsxFile(t, bomb), "uncompressed"},
		"column beyond the limit": {xlsxFile(t, wide), "columns"},
		"value without a header":  {xlsxFile(t, headless), "header"},
		"broken shared string":    {xlsxFile(t, badString), "Excel"},
		"too many rows":           {xlsxFile(t, excelParts(excelHeader+many.String())), "5000"},
		"over 2 MiB":              {huge, "2 MiB"},
		"cell over Excel's limit": {amplified(maxXLSXCellChars+1, 1), "32,767"},
		"repeated long strings":   {amplified(30000, 1200), "text"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if name == "zip bomb" && len(c.data) > MaxPriceListBytes {
				t.Fatalf("the bomb must pass the upload limit to test the unpacked one: %d bytes", len(c.data))
			}
			_, err := parsePriceListXLSX(c.data)
			var invalid *PriceListError
			if !errors.As(err, &invalid) || !strings.Contains(invalid.Message, c.want) {
				t.Fatalf("want a PriceListError mentioning %q, got %v", c.want, err)
			}
		})
	}
}

func TestPriceListXLSXRoundTrip(t *testing.T) {
	catalog := Catalog{ID: "wholesale", Name: "=Wholesale & Co", CurrencyDecimals: 2}
	items := []priceItem{
		{ProductID: 11, SKU: "-007", Product: "Mug <large>", Type: "simple", Price: ptr("5.00")},
		{ProductID: 22, ParentID: 20, SKU: "TEE-M", Product: "Tee", Variant: "Size: M", Type: "variation", Price: ptr("18.00"), CompareAtPrice: ptr("24.00"), QuantityPrices: []CatalogQuantityPrice{{10, "16.00"}, {50, "15.50"}, {100, "15.00"}, {200, "14.25"}}},
	}
	data, err := encodePriceListXLSX(catalog, items)
	if err != nil {
		t.Fatal(err)
	}
	list, err := parsePriceListXLSX(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Rows) != 2 || list.Rows[0].SKU != "-007" || list.Rows[0].Catalog != "=Wholesale & Co" || *list.Rows[0].Price != "5" || len(list.Rows[1].QuantityPrices) != 4 || list.Rows[1].QuantityPrices[3].Price != "14.25" || list.Rows[1].Line != 3 {
		t.Fatalf("round trip %+v", list.Rows)
	}
}

// Woo metadata is not trusted to hold a number: only a plain amount is written
// as one. Anything else is text, guarded in CSV and an inline string in XLSX.
func TestExportWritesOnlyPlainAmountsAsNumbers(t *testing.T) {
	formula, plain, tier := "=1+1", "12.50", "<v>1</v>"
	items := []priceItem{{ProductID: 7, SKU: "A", Product: "A", Type: "simple", Included: true, Price: &formula, CompareAtPrice: &plain,
		QuantityPrices: []CatalogQuantityPrice{{MinimumQuantity: 2, Price: tier}}}}
	catalog := Catalog{ID: "c", Name: "Wholesale", Currency: "EUR", CurrencyDecimals: 2}
	csvText, err := encodePriceListCSV(catalog, items)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(csvText, ",'=1+1,") || !strings.Contains(csvText, ",12.50,") {
		t.Fatalf("csv cells: %s", csvText)
	}
	body, err := encodePriceListXLSX(catalog, items)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	var sheet string
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "sheet1.xml") {
			r, _ := f.Open()
			var b bytes.Buffer
			_, _ = b.ReadFrom(r)
			sheet = b.String()
		}
	}
	if strings.Contains(sheet, "<v>=1+1</v>") || !strings.Contains(sheet, `t="inlineStr"><is><t xml:space="preserve">=1+1</t>`) {
		t.Fatalf("formula price written as a number: %s", sheet)
	}
	if strings.Contains(sheet, "<v><v>1</v></v>") || !strings.Contains(sheet, "&lt;v&gt;1&lt;/v&gt;") {
		t.Fatalf("markup in a tier price broke the sheet: %s", sheet)
	}
	if !strings.Contains(sheet, "<v>12.50</v>") {
		t.Fatalf("plain amount not a number: %s", sheet)
	}
}
