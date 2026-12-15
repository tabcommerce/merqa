package audit

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"io"
	"log/slog"
	"strings"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"unicode/utf8"
)

func TestIntegrationAuditRedactsPayload(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	token := uuid.New()
	ctx := context.Background()
	log := New(Deps{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	log.Record(ctx, Actor{StoreID: store, IntegrationID: token}, Write{Action: "product.update", ResourceType: "product", ResourceID: "7", Request: map[string]string{"private": "must-not-appear"}, Before: "must-not-appear", After: "must-not-appear"}, errors.New("must-not-appear"))
	var changes, message string
	if e := db.QueryRow(ctx, `SELECT changes::text,error FROM audit_events WHERE true`).Scan(&changes, &message); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(changes, token.String()) || strings.Contains(changes+message, "must-not-appear") {
		t.Fatalf("redaction %s %s", changes, message)
	}
}

func TestHistoricAuditErrorsRenderAsPlainText(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := context.Background()
	_, err := db.Exec(ctx, `INSERT INTO audit_events(action,resource_type,resource_id,outcome,error) VALUES('order.create','order','42','failed','Coupon &quot;bad&quot; failed.')`)
	if err != nil {
		t.Fatal(err)
	}
	log := New(Deps{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	rows, err := log.List(ctx, store, "", "", 0, 10)
	if err != nil || len(rows) != 1 || rows[0].Error != `Coupon "bad" failed.` {
		t.Fatalf("audit: %+v %v", rows, err)
	}
}

// K-06: the audit log keeps which fields a write touched and whether they changed, never the Woo
// values themselves (product text, coupon email restrictions, order notes).
func TestSummaryKeepsFieldNamesAndDigestsValues(t *testing.T) {
	got := summarize(map[string]any{
		"name": "Secret product", "regular_price": "19.99", "stock_quantity": 5, "manage_stock": true,
		"email_restrictions": []string{"vip@example.test"}, "meta": map[string]any{"note": "x"}, "sale_price": nil,
	}).(map[string]any)
	for _, kept := range []string{"stock_quantity", "manage_stock", "sale_price"} {
		if _, ok := got[kept]; !ok {
			t.Errorf("%s missing", kept)
		}
	}
	if got["stock_quantity"] != float64(5) || got["manage_stock"] != true || got["sale_price"] != nil {
		t.Errorf("scalars changed: %v", got)
	}
	for _, digested := range []string{"name", "regular_price", "email_restrictions", "meta"} {
		s, ok := got[digested].(string)
		if !ok || !strings.HasPrefix(s, "h:") || len(s) != 14 {
			t.Errorf("%s = %v, want a 12-hex digest", digested, got[digested])
		}
	}
	if summarize(map[string]any{"name": "Secret product"}).(map[string]any)["name"] != got["name"] {
		t.Error("the same value must digest the same, so before and after compare")
	}
	if summarize(map[string]any{"name": "Other"}).(map[string]any)["name"] == got["name"] {
		t.Error("different values must digest differently")
	}
	if list, ok := summarize([]string{"vip@example.test"}).(map[string]any); !ok || !strings.HasPrefix(list["_"].(string), "h:") {
		t.Errorf("non-object request = %v, want {\"_\": digest}", list)
	}
	if summarize(nil) != nil {
		t.Error("nothing written stays nothing")
	}
	raw, _ := json.Marshal(payload(Write{Request: map[string]any{"name": "Secret product"}, After: map[string]any{"name": "Secret product"}}))
	if strings.Contains(string(raw), "Secret") || !strings.Contains(string(raw), `"v":2`) || strings.Contains(string(raw), `"before"`) {
		t.Fatalf("payload = %s", raw)
	}
}

func TestFailureTextIsCut(t *testing.T) {
	long := strings.Repeat("é", 400)
	got := failureText(long)
	if utf8.RuneCountInString(got) != maxFailureText+1 || !strings.HasSuffix(got, "…") || !utf8.ValidString(got) {
		t.Fatalf("cut text has %d runes, valid=%t", utf8.RuneCountInString(got), utf8.ValidString(got))
	}
	if failureText("Invalid SKU.") != "Invalid SKU." {
		t.Fatal("short text changed")
	}
}

func TestSupportWritesWithAndWithoutModuleAudit(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	actor := Actor{StoreID: pgtest.Store(t, db), SupportName: "Kim"}
	log := New(Deps{DB: db, Logger: slog.Default()})
	for _, moduleRecords := range []bool{false, true} {
		ctx, finish := log.TrackSupport(t.Context(), actor, "saveThemeFiles")
		if moduleRecords {
			log.Record(ctx, Actor{StoreID: actor.StoreID}, Write{Action: "product.update", ResourceType: "product"}, nil)
		}
		finish()
	}
	rows, err := log.List(t.Context(), actor.StoreID, "", "", 0, 10)
	if err != nil || len(rows) != 2 || rows[0].Action != "product.update" || rows[1].ResourceID != "saveThemeFiles" {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if row.UserName != "Merqa support · Kim" {
			t.Fatal(row)
		}
	}
}

func TestSupportReplacementChecksRemovedIDs(t *testing.T) {
	staff := Actor{SupportName: "Kim"}
	key := func(id string) string { return id }
	before := []string{"a", "b", "c"}
	if CheckSupportReplacement(staff, before, []string{"a", "d", "e"}, key) == nil {
		t.Fatal("new IDs concealed bulk removal")
	}
	if err := CheckSupportReplacement(staff, before, []string{"a", "c"}, key); err != nil {
		t.Fatal(err)
	}
	if err := CheckSupportReplacement(Actor{}, before, nil, key); err != nil {
		t.Fatal(err)
	}
}
