package downloads

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"tabcommerce.io/platform/pgtest"
)

func TestRejectDuplicateOfferFiles(t *testing.T) {
	assignment := &DigitalAssignment{Offers: []DigitalOffer{{Files: []DigitalFile{
		{ID: "aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa"},
		{ID: "AAAAAAAA-AAAA-4AAA-AAAA-AAAAAAAAAAAA"},
	}}}}
	if err := Save(t.Context(), nil, 1, assignment); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted two spellings of one file: %v", err)
	}
}

func TestOfferLifetime(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.products(id,title,slug,product_kind,status)
 VALUES (10,'Book','book','variable','active'),(20,'Music','music','variable','active');
 INSERT INTO commerce.product_variants(id,product_id) VALUES (11,10),(12,10),(21,20);
 INSERT INTO commerce.orders(id,order_state,funds_state,paid_at) VALUES (1,'completed','paid',now());
 INSERT INTO commerce.order_lines(id,order_id,product_id,variant_id,quantity) VALUES (1,1,10,11,1)`)
	file := func(state string) DigitalFile {
		t.Helper()
		id := uuid.New()
		exec(`INSERT INTO commerce.digital_files(id,name,bytes,digest,storage_state) VALUES($1,'book.pdf',4,repeat('0',64),$2)`, id, state)
		return DigitalFile{ID: id.String()}
	}
	base, sold, bonus := file("ready"), file("ready"), file("ready")
	save := func(offers ...DigitalOffer) error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			return Save(ctx, tx, 10, &DigitalAssignment{Offers: offers})
		})
	}
	if err := save(DigitalOffer{Files: []DigitalFile{base, bonus}}, DigitalOffer{
		VariantID: 11, Files: []DigitalFile{sold}, Override: true, Max: 3, Days: 7,
	}); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []DigitalOffer{
		{VariantID: 21, Files: []DigitalFile{sold}},
		{VariantID: 99, Files: []DigitalFile{sold}},
		{Files: []DigitalFile{file("staging")}},
		{Files: []DigitalFile{{ID: uuid.NewString()}}},
	} {
		if err := save(invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid assignment %+v: %v", invalid, err)
		}
	}
	rejectFK := func(sql string, args ...any) {
		t.Helper()
		_, err := db.Exec(ctx, sql, args...)
		var failure *pgconn.PgError
		if !errors.As(err, &failure) || failure.Code != "23503" {
			t.Fatalf("expected a foreign key violation for %s: %v", sql, err)
		}
	}
	rejectFK("DELETE FROM commerce.digital_files WHERE id=$1", bonus.ID)
	rejectFK("UPDATE commerce.digital_files SET storage_state='deleting' WHERE id=$1", sold.ID)
	rejectFK("INSERT INTO commerce.digital_item_offers(sale_item_id,variant_id) SELECT id,21 FROM commerce.sale_items WHERE variant_id=12")
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := Snapshot(ctx, tx, 1, "accepted"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM commerce.product_variants WHERE id=11;
 SET CONSTRAINTS ALL IMMEDIATE`)
		if err != nil {
			return err
		}
		var removed bool
		err = tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM commerce.digital_item_offers)
 AND NOT EXISTS(SELECT FROM commerce.digital_item_files)`).Scan(&removed)
		if err == nil && !removed {
			return errors.New("deleted variant left an item assignment")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO commerce.product_variants(id,product_id) VALUES(11,10)")
	got, err := ReadOffers(ctx, db, 10)
	if err != nil || len(got) != 1 || got[0].VariantID != 0 || len(got[0].Files) != 2 ||
		got[0].Files[0].ID != base.ID || got[0].Files[1].ID != bonus.ID {
		t.Fatalf("recycled variant retained an override or changed defaults: %+v, %v", got, err)
	}
	exec(`DELETE FROM commerce.product_variants WHERE product_id=10;
 UPDATE commerce.products SET product_kind='simple' WHERE id=10;
 SET CONSTRAINTS ALL IMMEDIATE`)
	if got, err := ReadOffers(ctx, db, 10); err != nil || len(got) != 0 {
		t.Fatalf("kind change transferred defaults: %+v, %v", got, err)
	}
	if err := save(DigitalOffer{Files: []DigitalFile{base}}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE commerce.products SET product_kind='variable' WHERE id=10;
 INSERT INTO commerce.product_variants(id,product_id) VALUES(11,10);
 SET CONSTRAINTS ALL IMMEDIATE`)
	if got, err := ReadOffers(ctx, db, 10); err != nil || len(got) != 0 {
		t.Fatalf("new variant inherited a simple product assignment: %+v, %v", got, err)
	}
	var intact bool
	if err := db.QueryRow(ctx, `SELECT count(*)=1 AND bool_and(file_id=$1 AND max_downloads=3
 AND lifetime_days=7 AND accepted_text='accepted' AND revision=1 AND available)
 FROM commerce.download_access WHERE line_id=1`, sold.ID).Scan(&intact); err != nil || !intact {
		t.Fatalf("purchased grant changed: %v", err)
	}
}
