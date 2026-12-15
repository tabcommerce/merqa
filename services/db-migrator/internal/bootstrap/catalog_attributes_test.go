package bootstrap

import (
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestUpgradeCatalogAttributes(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 27))
	up(t)
	run(t, db, fixtureSQL(t, "catalog_attributes_seed"))
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 30))
	up(t)
	run(t, db, fixtureSQL(t, "catalog_attributes_check"))
	run(t, db, fixtureSQL(t, "metafield_filter_values"))
	if err := Run([]string{"down", "3"}); err != nil {
		t.Fatal(err)
	}
	holds(t, db, "restored old variant column", `SELECT EXISTS(SELECT FROM information_schema.columns WHERE table_schema='commerce' AND table_name='product_variants' AND column_name='option_values')`)
}

func TestCatalogOptionStorageHasNoDuplicateWritableRepresentation(t *testing.T) {
	db := pgtest.DB(t)
	holds(t, db, "normalized catalog columns", `SELECT NOT EXISTS(SELECT FROM information_schema.columns WHERE table_schema='commerce' AND
  (table_name,column_name) IN (('products','attributes'),('product_options','values'),('product_variants','option_values')))`)
}

func TestDefinitionNameMigrationRollback(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 31))
	up(t)
	run(t, db, `INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT gen_random_uuid(),kind,100,'','fr_FR',field,'Bois',repeat('a',64),gen_random_uuid()
 FROM (VALUES ('metafield_definition','name'),('metafield_value','label')) x(kind,field)`)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	holds(t, db, "only definition names removed", `SELECT count(*)=1 AND bool_and(object_type='metafield_value') FROM commerce.translation_fields`)
	up(t)
	holds(t, db, "trigger restored", `SELECT EXISTS(SELECT FROM pg_trigger WHERE tgname='remove_definition_name_translations')`)
}
