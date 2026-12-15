package cachepolicy

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestBacklogTriggersSafeBypass(t *testing.T) {
	db := pgtest.DB(t)
	ctx := t.Context()
	for _, tc := range []struct {
		sql  string
		want bool
	}{
		{"INSERT INTO commerce.cdn_purge_outbox DEFAULT VALUES", false},
		{"UPDATE commerce.cdn_purge_outbox SET created_at=now()-interval '31 seconds'", true},
		{"UPDATE commerce.cdn_purge_outbox SET status='dead',created_at=now()", true},
		{"DELETE FROM commerce.cdn_purge_outbox", false},
	} {
		if _, err := db.Exec(ctx, tc.sql); err != nil {
			t.Fatal(err)
		}
		if got, err := Backlog(ctx, db); got != tc.want || err != nil {
			t.Fatalf("%s: %t %v", tc.sql, got, err)
		}
	}
}

func TestBypassOnSharedResponsesOnly(t *testing.T) {
	for _, tc := range []struct {
		cookie, backlog, queryError bool
		want                        string
		wantReads                   int
	}{
		{false, true, false, "public, max-age=0, s-maxage=0, must-revalidate", 1},
		{false, false, true, "public, max-age=0, s-maxage=0, must-revalidate", 1},
		{true, true, false, "private, no-store", 0},
		{false, false, false, "public, max-age=0, s-maxage=3600, stale-while-revalidate=60", 1},
	} {
		r := httptest.NewRequest("GET", "/products/shirt", nil)
		if tc.cookie {
			r.Header.Set("Cookie", "merqa_cart=cart")
		}
		reads := 0
		w := httptest.NewRecorder()
		out := Wrap(w, r, false, func(context.Context) (bool, error) {
			reads++
			if tc.queryError {
				return false, errors.New("query failed")
			}
			return tc.backlog, nil
		})
		out.Header().Set("Cache-Control", "public, max-age=0, s-maxage=3600")
		out.WriteHeader(200)
		if got := w.Result().Header.Get("Cache-Control"); got != tc.want || reads != tc.wantReads {
			t.Fatalf("policy %q, reads %d", got, reads)
		}
	}
}
