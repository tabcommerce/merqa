package schemaversion

import (
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestStartupRefusesSchemaBehindAheadOrDirty(t *testing.T) {
	db := pgtest.DB(t)
	for _, tc := range []struct {
		v     int
		dirty bool
		ok    bool
	}{{Head - 1, false, false}, {Head + 1, false, false}, {Head, true, false}, {Head, false, true}} {
		if _, err := db.Exec(t.Context(), "UPDATE public.schema_migrations SET version=$1, dirty=$2", tc.v, tc.dirty); err != nil {
			t.Fatal(err)
		}
		if err := Check(t.Context(), db); (err == nil) != tc.ok {
			t.Fatalf("version=%d dirty=%v: %v", tc.v, tc.dirty, err)
		}
	}
}
