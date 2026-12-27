package downloads

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/domain/downloads/internal/filedb"
	"tabcommerce.io/platform/pgtest"
)

func TestRevokeFullyRefundedLine(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	_, err := db.Exec(ctx, `INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES(gen_random_uuid(),'book.pdf',20,repeat('a',64));
 INSERT INTO commerce.orders(id,order_state,funds_state,paid_at,total_amount,refunded_total) VALUES(1,'completed','partially_refunded',now(),31,11);
 INSERT INTO commerce.order_lines(order_id,id,quantity,total_net,total_tax) VALUES(1,11,1,10,1),(1,12,1,20,0);
 INSERT INTO commerce.download_grants(line_id,file_id,max_downloads) SELECT l.id,f.id,2 FROM commerce.order_lines l,commerce.digital_files f;
 INSERT INTO commerce.order_refunds(order_id,id,ledger_refund_id,amount,tax_amount) VALUES(1,9,gen_random_uuid(),11,1);
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) VALUES(1,9,11,1,10,1);`)
	if err != nil {
		t.Fatal(err)
	}
	var a, b, attempt uuid.UUID
	if err = db.QueryRow(ctx, `INSERT INTO commerce.download_events(id,grant_id,file_id,kind) SELECT gen_random_uuid(),id,file_id,'sent' FROM commerce.download_grants WHERE line_id=11 RETURNING grant_id,id`).Scan(&a, &attempt); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(ctx, `SELECT id FROM commerce.download_grants WHERE line_id=12`).Scan(&b); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{attempt, uuid.New()} {
		if _, err = reserve(ctx, db, filedb.ReserveParams{GrantID: a, Attempt: id}); !errors.Is(err, ErrDenied) {
			t.Fatal("fully returned line", err)
		}
	}
	if _, err = reserve(ctx, db, filedb.ReserveParams{GrantID: b, Attempt: uuid.New()}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `UPDATE commerce.orders SET refunded_total=total_amount`); err != nil {
		t.Fatal(err)
	}
	if _, err = reserve(ctx, db, filedb.ReserveParams{GrantID: b, Attempt: uuid.New()}); !errors.Is(err, ErrDenied) {
		t.Fatal("fully refunded order", err)
	}
}

func TestDownloadUsesPostedCurrencyScale(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	_, err := db.Exec(ctx, `INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES(gen_random_uuid(),'book.pdf',20,repeat('a',64));
	INSERT INTO commerce.orders(id,order_state,funds_state,paid_at,total_amount,refunded_total,price_decimals) VALUES(1,'completed','partially_refunded',now(),21.20,1.20,2);
	INSERT INTO commerce.order_lines(order_id,id,quantity,total_net,total_tax) VALUES(1,11,1,1.01,0.1919),(1,12,1,20,0);
	INSERT INTO commerce.download_grants(line_id,file_id,max_downloads) SELECT l.id,f.id,2 FROM commerce.order_lines l,commerce.digital_files f;
	INSERT INTO commerce.order_refunds(order_id,id,ledger_refund_id,amount,tax_amount) VALUES(1,9,gen_random_uuid(),1.20,.19);
	INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) VALUES(1,9,11,0,1.01,.19)`)
	if err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := db.QueryRow(ctx, `SELECT count(*)=2 AND bool_and(available=(line_id=12)) FROM commerce.download_access`).Scan(&ok); err != nil || !ok {
		t.Fatalf("fractional tax kept a fully refunded entitlement: %v", err)
	}
}

func TestDownloadUsesFrozenCaptureAmounts(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	_, err := db.Exec(ctx, `INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES(gen_random_uuid(),'book.pdf',20,repeat('a',64));
	INSERT INTO commerce.orders(id,checkout_id,provider_reference,currency,order_state,funds_state,paid_at,total_amount,refunded_total,price_decimals)
	VALUES(1,gen_random_uuid(),'payment','EUR','completed','partially_refunded',now(),21.24,1.24,2);
	INSERT INTO commerce.order_lines(order_id,id,quantity,total_net,total_tax) VALUES(1,11,1,1.04,0.208),(1,12,1,20,0);
	INSERT INTO commerce.download_grants(line_id,file_id,max_downloads) SELECT l.id,f.id,2 FROM commerce.order_lines l,commerce.digital_files f;
	INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale,original_lines)
	SELECT gen_random_uuid(),'native',checkout_id::text,2,1,'test','test','account',1,'payment','EUR',2124,id,1,2,'{"11":{"quantity":1,"net":104,"taxes":{"1":10,"2":10}},"12":{"quantity":1,"net":2000,"taxes":{}}}' FROM commerce.orders;
	INSERT INTO commerce.order_refunds(order_id,id,ledger_refund_id,amount,tax_amount) VALUES(1,9,gen_random_uuid(),1.24,.20);
	INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) VALUES(1,9,11,0,1.04,.20)`)
	if err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := db.QueryRow(ctx, `SELECT count(*)=2 AND bool_and(available=(line_id=12)) FROM commerce.download_access`).Scan(&ok); err != nil || !ok {
		t.Fatalf("download did not match the frozen tax split: %v", err)
	}
}
