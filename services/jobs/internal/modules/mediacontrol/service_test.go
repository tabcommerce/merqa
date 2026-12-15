package mediacontrol

import (
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestEnableLocalMediaOnce(t *testing.T) {
	db := pgtest.PristinePool(t)
	pgtest.Store(t, db)
	now := time.Now().UTC().Truncate(time.Microsecond)
	s := Service{DB: db, Now: func() time.Time { return now }}
	for range 2 {
		if err := s.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	var active bool
	if err := db.QueryRow(t.Context(), `SELECT r.state='active' AND r.observed_at=$1 AND u.allocated_bytes=0 FROM merchant_media_retention r JOIN merchant_media_usage u ON true`, now).Scan(&active); err != nil || !active {
		t.Fatalf("active=%v err=%v", active, err)
	}
}
