package forms

import (
	"bytes"
	"encoding/csv"
	"errors"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestCSVExportEscapesFormulas(t *testing.T) {
	for _, s := range []string{"=1", "+1", "-1", "@foo", "\t=1", "  +1"} {
		if safeCell(s) != "'"+s {
			t.Fatal(s)
		}
	}
	if safeCell("ordinary") != "ordinary" {
		t.Fatal("plain value changed")
	}

	db := pgtest.Pool(t)
	ctx := t.Context()
	service := New(db)
	d := FormDefinition{Handle: "contact", Title: "Contact", Status: "active", Fields: []FormField{{ID: "message", Label: "Message", Type: "text"}}}
	created, err := service.Save(ctx, 0, d, "create-form-1234", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := service.Save(ctx, 0, d, "create-form-1234", time.Time{})
	if err != nil || replayed.ID != created.ID {
		t.Fatal("create replay", err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO commerce.form_versions(form_id,revision,title,fields) VALUES($1,0,'','[]')`, created.ID); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO commerce.form_submissions(form_id,revision,values_json,mail_state) SELECT $1,0,jsonb_build_object('old','@formula'::text,'message','quote,",newline'||chr(10)),'skipped' FROM generate_series(1,501)`, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	if err = service.Export(ctx, created.ID, &data); err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(&data).ReadAll()
	if err != nil || len(records) != 502 || records[0][5] != "Unknown [message]" || records[0][6] != "Unknown [old]" {
		t.Fatal("export columns/pages", len(records), err)
	}
	for _, row := range records[1:] {
		if row[3] != "" || row[6] != "'@formula" || row[5] != "quote,\",newline\n" {
			t.Fatal(row)
		}
	}
	updated, err := service.Save(ctx, created.ID, d, "", created.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if err = service.Delete(ctx, created.ID, created.UpdatedAt); !errors.Is(err, ErrChanged) {
		t.Fatal("stale delete", err)
	}
	if err = service.Delete(ctx, updated.ID, updated.UpdatedAt); err != nil {
		t.Fatal(err)
	}
}
