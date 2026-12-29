package customdata_test

import (
	"fmt"
	"strconv"
	"testing"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/api/internal/modules/team"
	"tabcommerce.io/platform/pgtest"
)

func TestCompanyDirectoryPermissions(t *testing.T) {
	for op, want := range map[string]string{"listCompanyRecords": "customers.read", "saveCompanyRecord": "customers.write"} {
		if got, known := team.Required(op, "", ""); !known || got != want {
			t.Errorf("%s requires %q, want %q", op, got, want)
		}
	}
}

func TestCompanyDirectoryPaginationAndBuyerFilter(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx, store := t.Context(), pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.customers(id,email,first_name,last_name) VALUES
	 (71,'lead@example.test','Marin','Flores'),(72,'buyer@example.test','Kai','West');
	 INSERT INTO commerce.company_records(id,name,main_contact_id)
	 SELECT n,'North '||n,CASE WHEN n=51 THEN 71 END FROM generate_series(1,51) n;
	 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES
	 (52,51,'Warehouse','{"buyers":{"72":"ordering"}}'),
	 (53,1,'Warehouse','{"buyers":{"71":"admin"}}')`); err != nil {
		t.Fatal(err)
	}
	service := customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: db}})
	list := func(after, query, buyer, id string) customdata.CompanyPage {
		t.Helper()
		var page customdata.CompanyPage
		in := &customdata.CompanyQuery{Parent: "0", After: after, Query: query, Buyer: buyer, OnlyID: id}
		if err := service.Read(ctx, store, "companies/list", in, &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	first := list("0", "", "0", "0")
	if !first.HasMore || len(first.Nodes) != 50 {
		t.Fatalf("first page returned %d companies, has_more=%v", len(first.Nodes), first.HasMore)
	}
	for i, row := range first.Nodes {
		if row.ID != strconv.Itoa(i+1) {
			t.Fatalf("unexpected company at position %d: %s", i, row.ID)
		}
	}
	next := list(first.Nodes[49].ID, "", "0", "0")
	if next.HasMore || len(next.Nodes) != 1 || next.Nodes[0].ID != "51" {
		t.Fatal("cursor skipped or repeated a company, or surfaced locations")
	}
	for _, q := range []string{"MARIN FLORES", "Lead@Example"} {
		page := list("0", q, "0", "0")
		if page.HasMore || len(page.Nodes) != 1 || page.Nodes[0].ID != "51" {
			t.Errorf("expected contact search %q to filter before pagination", q)
		}
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.customers SET first_name=NULL,last_name=NULL WHERE id=71;
 INSERT INTO commerce.orders(customer_id,order_state,billing_address) VALUES(71,'completed','{"first_name":"Marin","last_name":"Flores"}')`); err != nil {
		t.Fatal(err)
	}
	if list("0", "", "0", "51").Nodes[0].MainContactName != "Marin Flores" || list("0", "", "0", "53").Nodes[0].BuyerNames["71"] != "Marin Flores" {
		t.Error("company and location lost the customer directory name")
	}
	// A main contact for company 51 can buy only at the unrelated location 53.
	page := list("0", "Warehouse", "71", "0")
	if len(page.Nodes) != 1 || page.Nodes[0].ID != "53" || len(page.Nodes[0].BuyerEmails) != 1 || page.Nodes[0].BuyerEmails["71"] != "lead@example.test" {
		t.Fatal("buyer filter crossed location assignments")
	}
	if len(list("0", "", "71", "52").Nodes) != 0 || len(list("0", "", "72", "52").Nodes) != 1 {
		t.Fatal("direct lookup did not enforce the requested buyer filter")
	}
}

func TestCompanyReceiptsExcludeContactDetails(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx, store := t.Context(), pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.customers(id,email,first_name) VALUES(71,'contact@example.test','Marin')`); err != nil {
		t.Fatal(err)
	}
	service := customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: db}})
	save := func(key, parent, fields string) customdata.CompanyRecord {
		t.Helper()
		body := fmt.Sprintf(`{"id":"0","parent":%q,"name":"North","expected_revision":"0","expected_schema_revision":"0","idempotency_key":%q,%s}`, parent, key, fields)
		var row customdata.CompanyRecord
		if err := service.Write(ctx, audit.Actor{StoreID: store}, "companies/save", []byte(body), &row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	company := save("company", "0", `"main_contact_id":"71","note":"Private note"`)
	location := save("location", company.ID, `"purchasing":{"buyers":{"71":"ordering"},"flexible":true,"address":{}},"billing_address":{"address_1":"Private road","country":"US","city":"Chicago","state":"IL","postcode":"60601"}`)
	if company.MainContactEmail != "contact@example.test" || location.BuyerNames["71"] != "Marin" {
		t.Fatal("expected live contact details on both responses")
	}
	var count int
	var private bool
	if err := db.QueryRow(ctx, `SELECT count(*),bool_or(coalesce(result_json::text,'') ~* 'contact@example|Marin|Private road|Private note|main_contact_id|buyers')
	 FROM commerce.custom_data_commands WHERE operation='company.save'`).Scan(&count, &private); err != nil {
		t.Fatal(err)
	}
	if count != 2 || private {
		t.Fatalf("expected two receipts without contact data, got count=%d, private=%v", count, private)
	}
}
