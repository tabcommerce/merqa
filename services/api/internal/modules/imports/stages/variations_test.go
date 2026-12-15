package stages

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/platform/pgtest"
)

func TestImportVariationCreatesParentOptionAndKeepsStock(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	parent, err := WriteProduct(ctx, tx, store, 0, json.RawMessage(`{"title":"Shoes","type":"variable","slug":"shoes","path":"/shoes/","post_status":"publish","stock_status":"instock"}`))
	if err != nil {
		t.Fatal(err)
	}
	sample := json.RawMessage(`{"title":"Shoes S","type":"variation","post_status":"publish","sku":"SH-S","options":{"Size":"Small"},"regular_price":"10","manage_stock":"yes","stock":4,"stock_status":"instock"}`)
	id, err := WriteVariation(ctx, tx, store, parent, 0, sample)
	if err != nil {
		t.Fatal(err)
	}
	next, err := WriteVariation(ctx, tx, store, parent, id, sample)
	if err != nil || next != id {
		t.Fatal(next, err)
	}
	var match bool
	if err = tx.QueryRow(ctx, `SELECT commerce.variant_selected_options(v.id)='[{"name":"Size","value":"Small"}]' AND regular_price=10 AND (SELECT sum(quantity) FROM commerce.stock_balances WHERE owner_id=v.id)=4 AND EXISTS(SELECT FROM commerce.product_options WHERE product_id=v.product_id AND name='Size' AND commerce.option_value_names(id) ? 'Small') FROM commerce.product_variants v WHERE id=$1`, id).Scan(&match); err != nil || !match {
		t.Fatal(match, err)
	}
}

func TestImportUpdateRejectsIncompleteSelection(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	parent, err := WriteProduct(ctx, tx, store, 0, json.RawMessage(`{"title":"Shoes","type":"variable","slug":"shoes","path":"/shoes/","post_status":"publish","stock_status":"instock"}`))
	if err != nil {
		t.Fatal(err)
	}
	write := func(id int64, options string) (int64, error) {
		return WriteVariation(ctx, tx, store, parent, id, json.RawMessage(`{"title":"Shoes","type":"variation","post_status":"publish","options":`+options+`,"regular_price":"10","stock_status":"instock"}`))
	}
	first, err := write(0, `{"Color":"Red","Size":"S"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = write(0, `{"Color":"Blue","Size":"M"}`); err != nil {
		t.Fatal(err)
	}
	if _, err = write(first, `{"Color":"Blue"}`); err == nil {
		t.Fatal("missing Size silently reused the previous selection")
	}
}

func TestImportedOptionIdentity(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	parent, err := WriteProduct(ctx, tx, store, 0, json.RawMessage(`{"title":"Top","type":"variable","slug":"top","path":"/top/","post_status":"publish"}`))
	if err != nil {
		t.Fatal(err)
	}
	declare := func(names ...string) {
		t.Helper()
		size := products.ProductOptionInput{Name: "Size"}
		for _, name := range names {
			size.Values = append(size.Values, products.ProductOptionValueInput{Name: name})
		}
		options := []products.ProductOptionInput{{Name: "Color", Values: []products.ProductOptionValueInput{{Name: "Green"}}}, size}
		if err := products.ImportTermAssignments(ctx, tx, parent, nil, nil, options); err != nil {
			t.Fatal(err)
		}
	}
	declare("Small", "Large")
	id, err := WriteVariation(ctx, tx, store, parent, 0, json.RawMessage(`{"title":"Top","type":"variation","options":{"Size":"Large"}}`))
	if err != nil {
		t.Fatal(err)
	}
	var optionID, valueID int64
	if err = tx.QueryRow(ctx, `SELECT o.id,x.id FROM commerce.product_options o JOIN commerce.product_option_values x ON x.option_id=o.id WHERE o.product_id=$1 AND o.name='Size' AND x.name='Large'`, parent).Scan(&optionID, &valueID); err != nil {
		t.Fatal(err)
	}
	declare("Large", "Small", "Medium")
	var match bool
	if err = tx.QueryRow(ctx, `SELECT commerce.option_value_names(option_id)='["Large","Small","Medium"]' AND commerce.variant_selected_options(variant_id)='[{"name":"Color","value":"Green"},{"name":"Size","value":"Large"}]' FROM commerce.variant_option_values WHERE variant_id=$1 AND option_id=$2 AND option_value_id=$3`, id, optionID, valueID).Scan(&match); err != nil || !match {
		t.Fatal(match, err)
	}
}
