package storeexit

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"tabcommerce.io/domain/commerce/pricing"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestDiscountsRoundTrip(t *testing.T) {
	ctx := t.Context()
	source, target := pgtest.PristinePool(t), pgtest.PristinePool(t)
	_, err := source.Exec(ctx, `INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES(10,'welcome','code','active',now(),'{"version":1,"action":{"kind":"fixed","amount_minor":30}}');
 INSERT INTO commerce.discount_code_batches(id,discount_id,total,generated,prefix,length,status) VALUES(123,10,1,1,'',8,'completed');
 INSERT INTO commerce.discount_codes(id,discount_id,code,batch_id) VALUES(21,10,'Welcome!',123)`)
	if err != nil {
		t.Fatal(err)
	}
	restored := 0
	for _, codec := range bundleCodecs {
		if codec.name != "discounts.json" && codec.name != "discount-codes.json" {
			continue
		}
		restored++
		var before, after bytes.Buffer
		n, err := codec.write(ctx, sqlc.New(source), uuid.Nil, time.Time{}, &before)
		if err != nil || n != 1 {
			t.Fatalf("%s export %d: %v", codec.name, n, err)
		}
		if err := codec.restore(ctx, exitrestore.New(target), uuid.Nil, time.Time{}, bytes.NewReader(before.Bytes()), n); err != nil {
			t.Fatal(err)
		}
		n, err = codec.write(ctx, sqlc.New(target), uuid.Nil, time.Time{}, &after)
		if err != nil || n != 1 || !bytes.Equal(before.Bytes(), after.Bytes()) {
			t.Fatalf("%s re-export %d: %v", codec.name, n, err)
		}
	}
	if restored != 2 {
		t.Fatalf("restored %d members", restored)
	}
	if err := exitrestore.New(target).AdvanceCustomIdentitySequences(ctx); err != nil {
		t.Fatal(err)
	}
	var rule, code int64
	if err := target.QueryRow(ctx, `SELECT nextval('commerce.discounts_id_seq'),nextval('commerce.discount_codes_id_seq')`).Scan(&rule, &code); err != nil || rule != 11 || code != 22 {
		t.Fatalf("sequences %d %d: %v", rule, code, err)
	}
}

func TestRestoreDiscountRejectsUnsupportedDefinition(t *testing.T) {
	archive := bytes.NewBufferString(fmt.Sprintf(`[
{"section":"discounts","row_key":[1],"fact":{"definition":{"version":%d,"action":{"kind":"free_shipping"}}}}
]
`, pricing.DefinitionVersion+1))
	err := restoreDiscountSection(t.Context(), nil, "discounts", archive, 1)
	var located *MemberError
	if !errors.Is(err, ErrInvalidBundle) || !errors.As(err, &located) || located.Line != 2 {
		t.Fatalf("invalid definition: %v", err)
	}
}
