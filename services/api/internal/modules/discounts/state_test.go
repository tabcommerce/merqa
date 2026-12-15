package discounts

import (
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"

	"testing"
)

func TestStateFilteringPrecedesPagination(t *testing.T) {
	svc, a := ruleStore(t, "UTC")
	for _, tc := range []struct {
		code       string
		start, end *string
	}{{"active", nil, nil}, {"scheduled", ptr("2099-01-01"), nil}, {"expired", nil, ptr("2000-01-01")}} {
		seedRule(t, svc, a.StoreID, tc.code, tc.start, tc.end)
	}
	for _, state := range []string{"active", "scheduled", "expired"} {
		rows, summary, err := svc.List(t.Context(), a.StoreID, ListQuery{State: state, Page: 1, PerPage: 1})
		if err != nil || len(rows) != 1 || rows[0].State != state || rows[0].Code != state || summary.Total != 1 {
			t.Fatalf("%s: %+v %+v %v", state, rows, summary, err)
		}
		rows, summary, err = svc.List(t.Context(), a.StoreID, ListQuery{State: state, Page: 2, PerPage: 1})
		if err != nil || len(rows) != 0 || summary.Total != 1 {
			t.Fatalf("empty page %s: %+v %+v %v", state, rows, summary, err)
		}
	}
	rows, _, err := svc.List(t.Context(), a.StoreID, ListQuery{Search: "sched", Page: 1, PerPage: 25})
	if err != nil || len(rows) != 1 || rows[0].Code != "scheduled" {
		t.Fatalf("search %+v %v", rows, err)
	}
}

func ruleStore(t *testing.T, _ string) (*Service, audit.Actor) {
	db := pgtest.Pool(t)
	return New(Deps{DB: db}), audit.Actor{StoreID: pgtest.Store(t, db)}
}
func seedRule(t *testing.T, svc *Service, store uuid.UUID, code string, start, end *string) int64 {
	t.Helper()
	var id int64
	err := svc.deps.DB.QueryRow(t.Context(), `WITH d AS (INSERT INTO commerce.discounts(title,method,status,starts_at,ends_at,definition)
 VALUES ($1,'code','active',coalesce($2::timestamptz,'1990-01-01'),$3,'{"version":1,"action":{"kind":"fixed","amount_minor":100}}') RETURNING id)
 INSERT INTO commerce.discount_codes(discount_id,code) SELECT id,$1 FROM d RETURNING discount_id`, code, start, end).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
func ptr(v string) *string { return &v }
