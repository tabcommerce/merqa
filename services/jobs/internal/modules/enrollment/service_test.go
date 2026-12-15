package enrollment

import (
	"slices"
	"testing"
	"time"

	"tabcommerce.io/platform/pgtest"
)

// Enrollment records app features without creating a commerce mirror.
func TestStoreIsEnrolledOnce(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	pgtest.Store(t, db)
	first := time.Now().UTC().Truncate(time.Microsecond)
	at := first
	s := Service{DB: db, Now: func() time.Time { return at }}
	for i := 0; i < 2; i++ {
		if err := s.Run(ctx); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Hour)
	}
	var observed time.Time
	var features []string
	var mirror bool
	if err := db.QueryRow(ctx, `SELECT observed_at, features, to_regclass('commerce.mirror_states') IS NOT NULL FROM billing_entitlement_observations WHERE state='active'`).Scan(&observed, &features, &mirror); err != nil {
		t.Fatal(err)
	}
	if !observed.Equal(first) {
		t.Fatalf("observation changed on retry: %v", observed)
	}
	if mirror || !slices.Contains(features, "api_access") {
		t.Fatalf("mirror %v, features %v", mirror, features)
	}
}
