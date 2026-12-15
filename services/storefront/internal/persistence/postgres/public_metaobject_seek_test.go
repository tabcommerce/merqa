package postgres_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/platform/pgtest"
)

func TestPublicMetaobjectSeekUnderRestrictedRole(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	execSQL := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	role := "metaobject_seek_" + uuid.NewString()
	quotedRole := pgx.Identifier{role}.Sanitize()
	execSQL(`CREATE ROLE ` + quotedRole + ` NOLOGIN`)
	execSQL(`GRANT USAGE ON SCHEMA commerce TO ` + quotedRole)
	execSQL(`GRANT EXECUTE ON FUNCTION commerce.public_metaobject_page(text,text,bigint,boolean,boolean,text,integer), commerce.public_metaobject_count(text,text) TO ` + quotedRole)

	execSQL(`INSERT INTO commerce.metaobject_definitions(id,type,name,storefront_access) VALUES
		(1,'guide','Guide','public_read'),(2,'private','Private','none')`)
	execSQL(`INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status) VALUES
		(1,1,'guide-a','active'),(2,1,'guide-b','active'),(3,1,'guide-c','draft'),(4,2,'guide-d','active')`)

	execSQL(`SET LOCAL ROLE ` + quotedRole + `; SET LOCAL search_path = pg_temp, pg_catalog`)
	t.Run("page", func(t *testing.T) {
		tx, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		var handle string
		var ordinal int64
		err = tx.QueryRow(ctx, `SELECT handle, ordinal FROM commerce.public_metaobject_page('guide','guide-',0,true,true,'',1)`).Scan(&handle, &ordinal)
		if err != nil || handle != "guide-b" || ordinal != 1 {
			t.Fatalf("public page = (%q, %d), %v; want (guide-b, 1)", handle, ordinal, err)
		}
	})
	t.Run("count", func(t *testing.T) {
		tx, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		var total int64
		err = tx.QueryRow(ctx, `SELECT commerce.public_metaobject_count('guide','guide-')`).Scan(&total)
		if err != nil || total != 2 {
			t.Fatalf("public count = %d, %v; want 2", total, err)
		}
	})
	t.Run("privileges", func(t *testing.T) {
		var canReadEntries, canInvokeLimit bool
		err := tx.QueryRow(ctx, `SELECT has_table_privilege($1,'SELECT'), has_function_privilege($2,'EXECUTE')`,
			`commerce.metaobject_entries`, `commerce.check_public_metaobject_page_limit(integer)`).Scan(&canReadEntries, &canInvokeLimit)
		if err != nil || canReadEntries || canInvokeLimit {
			t.Fatalf("role grants: entries=%v limit=%v err=%v", canReadEntries, canInvokeLimit, err)
		}
	})
	t.Run("limit", func(t *testing.T) {
		_, err := tx.Exec(ctx, `SELECT FROM commerce.public_metaobject_page('guide','guide-',0,true,true,'',52)`)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "22023" {
			t.Fatalf("public page above the limit: %v; want SQLSTATE 22023", err)
		}
	})
}
