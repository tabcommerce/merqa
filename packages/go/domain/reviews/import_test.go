package reviews

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func parseSample(t *testing.T, name string) ImportFile {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out, err := ParseImport(f)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out
}

// CASE-G3-IMPORT: the same review has the same key however often and in whichever format it is
// uploaded, so the store's unique import key makes a repeated import write nothing twice.
func TestCSVAndJudgeMeImportsAreIdempotent(t *testing.T) {
	merqa := parseSample(t, "merqa-reviews.csv")
	if merqa.Format != "csv" || merqa.Total != 4 || len(merqa.Rows) != 3 || len(merqa.Problems) != 1 {
		t.Fatalf("merqa sample: %+v", merqa)
	}
	r := merqa.Rows[0]
	if r.Line != 2 || r.Product.SKU != "MUG-1" || r.Rating != 5 || r.Title != "Great" || r.Body != "Lovely mug,\nholds heat" || r.Author != "Ada Buyer" || r.Email != "ada@example.test" ||
		r.Date != "2025-04-01T00:00:00Z" || !r.Verified || r.Reply != "Thanks!" || r.Source != "csv" || len(r.Key) != 64 ||
		len(r.Photos) != 2 || r.Photos[0] != "https://cdn.example.test/a.jpg" || r.Photos[1] != "https://cdn.example.test/b.jpg" {
		t.Fatalf("first row %+v", r)
	}
	if second := merqa.Rows[1]; second.Line != 4 || second.Rating != 4 || second.Verified || second.Date != "2025-04-02T10:00:00Z" || len(second.Photos) != 0 {
		t.Fatalf("second row %+v", second)
	}
	// The file repeats its first review on a later line: reported, not imported twice.
	if p := merqa.Problems[0]; p.Line != 6 || p.Field != "row" || !strings.Contains(p.Message, "line 2") {
		t.Fatalf("in-file duplicate: %+v", p)
	}
	again := parseSample(t, "merqa-reviews.csv")
	for i := range merqa.Rows {
		if again.Rows[i].Key != merqa.Rows[i].Key {
			t.Fatalf("row %d changed its key between two reads of the same file", i)
		}
	}

	judgeme := parseSample(t, "judgeme-export.csv")
	if judgeme.Format != "judgeme" || judgeme.Total != 3 || len(judgeme.Rows) != 3 || len(judgeme.Problems) != 0 {
		t.Fatalf("judge.me sample: %+v", judgeme)
	}
	j := judgeme.Rows[0]
	// A Judge.me product ID may be a Shopify ID: the handle names the product.
	if j.Product.Handle != "stoneware-mug" || j.Product.ID != 0 || j.Author != "Cleo" || j.Rating != 5 || j.Date != "2024-12-24T09:30:00Z" || j.Reply != "We are glad" || j.Source != "judgeme" ||
		len(j.Photos) != 2 || j.Photos[0] != "https://cdn.example.test/x.png" {
		t.Fatalf("judge.me row %+v", j)
	}
	// The third Judge.me row is the Merqa file's third review (same product handle, rating, day,
	// reviewer and text, written with other spacing and case): one key across formats.
	if judgeme.Rows[2].Key != merqa.Rows[2].Key {
		t.Fatalf("the same review has two keys across formats: %+v / %+v", judgeme.Rows[2], merqa.Rows[2])
	}

	a := ImportRow{Product: ImportProduct{SKU: "MUG-1"}, Rating: 5, Author: "Ada  Buyer", Body: "Lovely  mug ", Date: "2025-04-01T10:00:00Z"}
	b := ImportRow{Product: ImportProduct{SKU: "mug-1"}, Rating: 5, Author: "ada buyer", Body: "Lovely mug", Date: "2025-04-01T18:30:00Z"}
	if ImportKey(a) != ImportKey(b) {
		t.Fatal("whitespace, case or time of day changed the key")
	}
	c, d := b, b
	c.Body, d.Rating = "Different text", 4
	if ImportKey(c) == ImportKey(b) || ImportKey(d) == ImportKey(b) {
		t.Fatal("different reviews share a key")
	}
}

// CASE-G3-IMPORT: a row that cannot be imported is reported with its line and field; the rest of the
// file is still read. Only a file that cannot be read at all is refused.
func TestMalformedRowsAreReportedPerRow(t *testing.T) {
	out := parseSample(t, "malformed-rows.csv")
	if out.Total != 9 || len(out.Rows) != 2 {
		t.Fatalf("malformed sample: total %d rows %d problems %+v", out.Total, len(out.Rows), out.Problems)
	}
	fields := map[int]string{}
	for _, p := range out.Problems {
		if p.Message == "" {
			t.Errorf("line %d: a problem without a message", p.Line)
		}
		fields[p.Line] = p.Field
	}
	want := map[int]string{2: "rating", 3: "product", 4: "body", 5: "date", 6: "photo_urls", 8: "row", 9: "email"}
	if len(fields) != len(want) {
		t.Errorf("problems %+v, want lines %v", out.Problems, want)
	}
	for line, field := range want {
		if fields[line] != field {
			t.Errorf("line %d: problem field %q, want %q (%+v)", line, fields[line], field, out.Problems)
		}
	}
	if out.Rows[0].Line != 7 || out.Rows[1].Line != 10 {
		t.Errorf("valid rows around the bad ones were not kept: %+v", out.Rows)
	}

	// Bad encoding: a Latin-1 row is reported on its own line; the UTF-8 rows of the file still import.
	latin1 := "product_id,rating,body,author,date\n7,5,Tr\xe8s bien,Ad\xe8le,2025-01-01\n7,5,Très bien,Adèle,2025-01-02\n"
	out, err := ParseImport(strings.NewReader(latin1))
	if err != nil || len(out.Rows) != 1 || out.Rows[0].Line != 3 || len(out.Problems) != 1 || out.Problems[0].Line != 2 || out.Problems[0].Field != "row" {
		t.Fatalf("bad encoding: %+v %v", out, err)
	}

	// Missing columns, binary input, an oversized file and too many rows refuse the whole file.
	huge := "product_id,rating,body,author,date\n7,5," + strings.Repeat("x", MaxImportBytes) + ",Ada,2025-01-01\n"
	many := "product_id,rating,body,author,date\n" + strings.Repeat("7,5,Good,Ada,2025-01-01\n", MaxImportRows+1)
	for name, file := range map[string]string{"empty": "", "no product column": "rating,body,author,date\n5,x,Ada,2025-01-01\n", "no author column": "product_id,rating,body,date\n7,5,x,2025-01-01\n",
		"binary": "\xff\xfe\x00\x01,\x02\n", "over 5 MB": huge, "too many rows": many} {
		if _, err := ParseImport(strings.NewReader(file)); !errors.Is(err, ErrImportFile) {
			t.Errorf("%s: %v, want ErrImportFile", name, err)
		}
	}
}

// A file with photo links and product handles is not Judge.me's unless it has Judge.me's own
// reviewer column (or its curated column): the format decides how rows are read.
func TestJudgeMeNeedsItsOwnColumns(t *testing.T) {
	csv := "rating,body,author,date,product_handle,picture_urls\n" +
		"5,Lovely,Cleo,2024-12-24,stoneware-mug,https://cdn.example.test/x.png\n"
	out, err := ParseImport(strings.NewReader(csv))
	if err != nil || out.Format != "csv" {
		t.Fatalf("a plain file with photos: format %q %v", out.Format, err)
	}
	judgeme := "rating,body,reviewer_name,review_date,product_handle,picture_urls\n" +
		"5,Lovely,Cleo,2024-12-24 09:30:00 UTC,stoneware-mug,https://cdn.example.test/x.png\n"
	if out, err := ParseImport(strings.NewReader(judgeme)); err != nil || out.Format != "judgeme" {
		t.Fatalf("Judge.me's columns: format %q %v", out.Format, err)
	}
}
