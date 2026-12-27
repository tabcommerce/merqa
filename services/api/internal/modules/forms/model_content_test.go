package forms

import (
	"bytes"
	"encoding/csv"
	"strings"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestHistoricalSubmissionLabels(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.forms(id,title,handle,status,fields,create_key,create_digest) VALUES(5,'Sizing','sizing','active','[{"key":"note","label":"Size","type":"select","options":["L","M"]},{"key":"accept","label":"Consent A","type":"consent"}]','create','abc');
 SELECT commerce.submit_form(5,1,'{"note":"L","accept":true}','','en','key-one-123');
 UPDATE commerce.forms SET title='Shipping',fields='[{"key":"note","label":"Location","type":"text"}]' WHERE id=5;
 SELECT commerce.submit_form(5,2,'{"note":"London"}','','en','key-two-123')`); err != nil {
		t.Fatal(err)
	}
	s := New(db)
	page, err := s.AdminSubmissions(ctx, 5, 0, 1, 10, "")
	if err != nil || len(page.Items) != 2 || len(page.Columns) != 3 {
		t.Fatalf("history %+v %v", page, err)
	}
	if page.Items[1].Revision != 1 || page.Items[1].Title != "Sizing" || page.Items[1].Fields[1].Label != "Consent A" || page.Items[1].Fields[0].Options[0] != "L" {
		t.Fatalf("old definition %+v", page.Items[1])
	}
	if len(page.Items[1].DefinitionDigest) != 64 || page.Items[0].DefinitionDigest == page.Items[1].DefinitionDigest {
		t.Fatal("form digest missing or reused after a definition change")
	}
	var buf bytes.Buffer
	if err = s.Export(ctx, 5, &buf); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	var size, location bool
	for i, col := range rows[0] {
		if strings.Contains(col, "Size") {
			size = rows[2][i] == "L" && rows[1][i] == ""
		}
		if strings.Contains(col, "Location") {
			location = rows[1][i] == "London" && rows[2][i] == ""
		}
	}
	if !size || !location {
		t.Fatal(rows)
	}
}
