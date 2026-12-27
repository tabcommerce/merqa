// Package mediarefs checks both paths into the frozen shared media migration.
package mediarefs

import _ "embed"

// Source is also included verbatim in the standalone offline audit.
//
//go:embed source.sql
var Source string

// Check runs in the same transaction as the conversion. Keep the source
// stable until migration 60 has replaced its legacy columns.
var Check = `LOCK TABLE commerce.products, commerce.product_variants, commerce.product_brands,
 commerce.collections, commerce.content_entries, commerce.media_files IN SHARE ROW EXCLUSIVE MODE NOWAIT;
DO $media$
DECLARE missing bigint;
BEGIN
 ` + Source + `
 SELECT count(*) INTO missing FROM source_images WHERE file_id IS NULL AND url IS NULL;
 IF missing > 0 THEN
   RAISE EXCEPTION 'shared media conversion could not be verified: % unresolved media references; repair the source copy before retrying', missing;
 END IF;
END $media$;`
