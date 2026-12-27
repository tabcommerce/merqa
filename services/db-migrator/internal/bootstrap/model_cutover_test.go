package bootstrap

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tabcommerce.io/platform/schemaversion"
)

// The pre-release order branch forked after 59. Its migration numbers overlap
// the shared-media history but none of those databases has the new gallery.
func TestDistinguishMediaAndAnnotationHistories(t *testing.T) {
	db, dir, dsn := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 59))
	up(t)
	t.Setenv("MIGRATIONS_DIR", dir)
	seed(t, db)
	for v := 60; v <= 71; v++ {
		files, err := filepath.Glob(filepath.Join(dir, fmt.Sprintf("%06d_*.up.sql", v+1)))
		if err != nil || len(files) != 1 {
			t.Fatalf("migration %d: %v %v", v+1, files, err)
		}
		sql, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		run(t, db, string(sql)+fmt.Sprintf("\nUPDATE public.schema_migrations SET version=%d", v))
		if v != 60 && v != 71 {
			continue
		}
		for _, args := range [][]string{{"up"}, {"down", "1"}} {
			if err := Run(args); err == nil || !strings.Contains(err.Error(), "shared media") {
				t.Fatalf("version %d, %v should reject an unrelated history before writing: %v", v, args, err)
			}
			got, dirty, err := schemaversion.Applied(t.Context(), db)
			if err != nil || got != v || dirty {
				t.Fatalf("unexpected version %d dirty=%t: %v", got, dirty, err)
			}
			holds(t, db, "original data intact", "SELECT NOT archived AND tags='{}' FROM commerce.orders WHERE id=813")
		}
	}

	// Rehearse the offline conversion on the isolated copy. Apply precisely
	// the missing migration, without replaying the orders or customer work.
	run(t, db, `UPDATE commerce.orders SET archived=true, tags=ARRAY['keep'] WHERE id=813;
		INSERT INTO commerce.media_files(id,mime_type,url,alt_text) VALUES (42,'image/png','/cover','Tea');
		UPDATE commerce.products SET images='[{"id":42}]' WHERE id=812`)
	body, err := os.ReadFile(filepath.Join(dir, "000060_shared_media.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	run(t, db, string(body))
	holds(t, db, "gallery and order annotations survive the offline conversion",
		`SELECT archived AND tags=ARRAY['keep'] AND commerce.product_cover_url(812)='/cover'
		FROM commerce.orders WHERE id=813`)
	converted := schemaDump(t, dsn)
	_, freshDir, freshDSN := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, freshDir, 72))
	up(t)
	if !bytes.Equal(converted, schemaDump(t, freshDSN)) {
		t.Fatal("converted schema differs from a clean install at 72")
	}
}
