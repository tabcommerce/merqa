package analytics

import (
	"context"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestConsentReportIsDailyAndStoreScoped(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	other := pgtest.IsolatedPool(t)
	if _, err := other.Exec(t.Context(), `INSERT INTO consent_daily(market,day,shown,accepted,rejected)
 VALUES ('de',(now() at time zone 'UTC')::date,99,99,99)`); err != nil {
		t.Fatal(err)
	}
	_, err := db.Exec(context.Background(), `INSERT INTO consent_daily(market,day,shown,accepted,rejected)
 VALUES ('de',(now() at time zone 'UTC')::date,7,3,2), ('de',current_date-100,1,1,1)`)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := New(Deps{DB: db}).ConsentReport(context.Background(), store)
	if err != nil || len(rows) != 1 || rows[0].Shown != 7 || rows[0].Rejected != 2 || rows[0].Accepted != 3 {
		t.Fatalf("%+v %v", rows, err)
	}
}
