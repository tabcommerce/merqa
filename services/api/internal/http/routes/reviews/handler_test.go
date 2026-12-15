package reviews_test

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/routes/reviews"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/reviews"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type routes struct {
	t     *testing.T
	r     *chi.Mux
	store uuid.UUID
}

// newRoutes signs a member into exactly one store; any other store header carries no membership.
func newRoutes(t *testing.T) (*routes, *pgxpool.Pool) {
	t.Helper()
	db := pgtest.Pool(t)
	rt := &routes{t: t, r: chi.NewRouter(), store: pgtest.Store(t, db)}
	user := uuid.New()
	if _, err := db.Exec(t.Context(), "INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Owner','x')", user, user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(context.Background(), "DELETE FROM users WHERE id=$1", user) })
	rt.r.Use(identity.Middleware(func(_ context.Context, token string, id uuid.UUID) (accounts.Access, error) {
		a := accounts.Access{UserID: user, Role: "owner"}
		if token == rt.store.String() {
			a.StoreID = rt.store
		}
		return a, nil
	}, false))
	key, _ := sealedbox.GenerateKey()
	front, _ := sealedbox.GenerateKey()
	service := module.New(module.Deps{DB: db, Audit: audit.New(audit.Deps{DB: db}), Key: key, StorefrontKey: front.Public(), Now: time.Now})
	reviews.NewHandler(service).Register(humachi.New(rt.r, huma.DefaultConfig("test", "1")))
	return rt, db
}

func (rt *routes) send(req *http.Request, store uuid.UUID) (int, string) {
	rt.t.Helper()
	req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: store.String()})
	req.Header.Set(identity.StoreHeader, store.String())
	rec := httptest.NewRecorder()
	rt.r.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func (rt *routes) call(method, path, body string, want int, into any) string {
	rt.t.Helper()
	req := httptest.NewRequest(method, "/api/v1/reviews"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	got, out := rt.send(req, rt.store)
	if got != want {
		rt.t.Fatalf("%s %s: %d %s", method, path, got, out)
	}
	if into != nil {
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(out), &envelope); err != nil {
			rt.t.Fatal(err)
		}
		if err := json.Unmarshal(envelope.Data, into); err != nil {
			rt.t.Fatalf("%s %s: %v in %s", method, path, err, out)
		}
	}
	return out
}

func (rt *routes) upload(name string, content []byte, want int, into any) string {
	rt.t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", name)
	if err != nil {
		rt.t.Fatal(err)
	}
	part.Write(content)
	w.Close()
	req := httptest.NewRequest("POST", "/api/v1/reviews/import/parse", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	got, out := rt.send(req, rt.store)
	if got != want {
		rt.t.Fatalf("parse %s: %d %s", name, got, out)
	}
	if into != nil {
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(out), &envelope); err != nil {
			rt.t.Fatal(err)
		}
		if err := json.Unmarshal(envelope.Data, into); err != nil {
			rt.t.Fatal(err)
		}
	}
	return out
}

type parsed struct {
	Format   string            `json:"format"`
	Rows     []json.RawMessage `json:"rows"`
	Problems []struct {
		Line  int    `json:"line"`
		Field string `json:"field"`
	} `json:"problems"`
}

type result struct {
	Line     int    `json:"line"`
	Outcome  string `json:"outcome"`
	ReviewID int64  `json:"review_id"`
}

type review struct {
	ID      int64  `json:"id"`
	Status  string `json:"status"`
	Version string `json:"version"`
	Rating  int    `json:"rating"`
	Replies []struct {
		ID        int64     `json:"id"`
		Text      string    `json:"text"`
		CreatedAt time.Time `json:"created_at"`
	} `json:"replies"`
}

type list struct {
	Items []review `json:"items"`
	Total int      `json:"total"`
}

func sample(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../../../../../../packages/go/domain/reviews/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func batch(t *testing.T, rows []json.RawMessage, status string, dry bool) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"dry_run": dry, "status": status, "rows": rows})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A signed-in member parses a Judge.me export, checks it, imports it held, and moderates the result:
// the whole Admin path, with no app installation, grant or integration token anywhere.
func TestMemberImportsAndModeratesReviews(t *testing.T) {
	rt, db := newRoutes(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status,sku) VALUES('Stoneware mug','stoneware-mug','simple','active','MUG-1')`); err != nil {
		t.Fatal(err)
	}

	var file parsed
	rt.upload("judgeme.csv", sample(t, "judgeme-export.csv"), 200, &file)
	if file.Format != "judgeme" || len(file.Rows) == 0 {
		t.Fatalf("parsed Judge.me export: %+v", file)
	}
	var checked []result
	rt.call("POST", "/import", batch(t, file.Rows, "hold", true), 200, &checked)
	for _, r := range checked {
		if r.Outcome != "ready" && r.Outcome != "invalid" {
			t.Fatalf("check: %+v", checked)
		}
	}
	var empty list
	if rt.call("GET", "?status=hold", "", 200, &empty); empty.Total != 0 || empty.Items == nil {
		t.Fatalf("the check stored reviews: %+v", empty)
	}

	var imported []result
	rt.call("POST", "/import", batch(t, file.Rows, "hold", false), 200, &imported)
	created := 0
	for _, r := range imported {
		if r.Outcome == "created" {
			created++
		}
	}
	if created == 0 {
		t.Fatalf("import: %+v", imported)
	}
	var again []result
	rt.call("POST", "/import", batch(t, file.Rows, "hold", false), 200, &again)
	for _, r := range again {
		if r.Outcome == "created" {
			t.Fatalf("a repeated import created a review: %+v", again)
		}
	}

	var held list
	rt.call("GET", "?status=hold", "", 200, &held)
	if held.Total != created || held.Items[0].Status != "unapproved" || held.Items[0].Version == "" {
		t.Fatalf("held reviews: %+v", held)
	}
	var matches list
	rt.call("GET", "?status=hold&search=dOeS+the+jOb", "", 200, &matches)
	if matches.Total != 1 || len(matches.Items) != 1 {
		t.Fatalf("body search: %+v", matches)
	}
	target := held.Items[0]
	path := "/" + itoa(target.ID) + "/moderate"

	// Validation and guards come before any write.
	rt.call("POST", path, `{"action":"publish","expected_version":"`+target.Version+`","idempotency_key":"moderate-key-0001"}`, 422, nil)
	rt.call("POST", path, `{"action":"edit_reply","expected_version":"`+target.Version+`","idempotency_key":"moderate-key-0002","text":"x"}`, 422, nil)
	rt.call("POST", path, `{"action":"approve","expected_version":"stale","idempotency_key":"moderate-key-0003"}`, 409, nil)
	rt.call("POST", "/999999/moderate", `{"action":"approve","expected_version":"1","idempotency_key":"moderate-key-0004"}`, 404, nil)

	const approve = `{"action":"approve","expected_version":"%s","idempotency_key":"moderate-key-0005"}`
	var approved review
	rt.call("POST", path, strings.Replace(approve, "%s", target.Version, 1), 200, &approved)
	if approved.Status != "approved" || approved.Version == target.Version {
		t.Fatalf("approved: %+v", approved)
	}
	// The same key again answers the stored result and changes nothing.
	var replay review
	rt.call("POST", path, strings.Replace(approve, "%s", target.Version, 1), 200, &replay)
	if replay.Version != approved.Version || replay.Status != "approved" {
		t.Fatalf("replayed approval: %+v", replay)
	}

	var replied review
	rt.call("POST", path, `{"action":"reply","expected_version":"`+approved.Version+`","idempotency_key":"moderate-key-0006","text":"Thank you!"}`, 200, &replied)
	last := replied.Replies[len(replied.Replies)-1]
	if last.Text != "Thank you!" || last.ID < 1 || last.CreatedAt.IsZero() {
		t.Fatalf("reply: %+v", replied)
	}
	var edited review
	rt.call("POST", path, `{"action":"edit_reply","expected_version":"`+replied.Version+`","idempotency_key":"moderate-key-0007","text":"Thanks a lot!","reply_id":`+itoa(last.ID)+`}`, 200, &edited)
	if got := edited.Replies[len(edited.Replies)-1].Text; got != "Thanks a lot!" {
		t.Fatalf("edited reply: %q", got)
	}
	var trashed review
	rt.call("POST", path, `{"action":"trash","expected_version":"`+edited.Version+`","idempotency_key":"moderate-key-0008"}`, 200, &trashed)
	if trashed.Status != "trash" {
		t.Fatalf("trashed: %+v", trashed)
	}

	var all list
	rt.call("GET", "?status=all", "", 200, &all)
	if all.Total != created {
		t.Fatalf("all after trash: %+v", all)
	}
	var published, bin list
	rt.call("GET", "?status=approve", "", 200, &published)
	rt.call("GET", "?status=trash", "", 200, &bin)
	if bin.Total != 1 || bin.Items[0].ID != target.ID {
		t.Fatalf("trash: %+v", bin)
	}
	for _, r := range published.Items {
		if r.ID == target.ID {
			t.Fatal("a trashed review is listed as published")
		}
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action LIKE 'review%'`).Scan(&n); err != nil || n < 5 {
		t.Fatalf("activity log entries: %d %v", n, err)
	}

	// Another store's member header is not a membership here, and that store holds none of this.
	req := httptest.NewRequest("GET", "/api/v1/reviews", nil)
	if code, out := rt.send(req, uuid.New()); code != 403 && code != 404 {
		t.Fatalf("foreign store: %d %s", code, out)
	}
	anonymous := httptest.NewRecorder()
	rt.r.ServeHTTP(anonymous, httptest.NewRequest("GET", "/api/v1/reviews", nil))
	if anonymous.Code != 401 {
		t.Fatalf("anonymous list: %d", anonymous.Code)
	}
}

// Bad files are refused whole, bad rows are reported by line, and an unknown product is an invalid
// row of its batch rather than a failed request.
func TestImportReportsProblemsPerRow(t *testing.T) {
	rt, db := newRoutes(t)
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(7,'Plate','plate','simple','active')`); err != nil {
		t.Fatal(err)
	}
	if out := rt.upload("notes.csv", []byte("just,some,columns\n1,2,3\n"), 422, nil); !strings.Contains(out, "invalid_review_file") {
		t.Fatalf("unknown columns: %s", out)
	}
	rt.upload("big.csv", bytes.Repeat([]byte("a"), 5<<20+1), 413, nil)

	var file parsed
	rt.upload("reviews.csv", sample(t, "malformed-rows.csv"), 200, &file)
	if file.Format != "csv" || len(file.Rows) != 2 || len(file.Problems) == 0 {
		t.Fatalf("parsed malformed sample: %+v", file)
	}
	for _, p := range file.Problems {
		if p.Line < 2 || p.Field == "" {
			t.Fatalf("problem without a line or field: %+v", file.Problems)
		}
	}
	// The first good row again, pointed at a product the store does not have.
	var unknown map[string]any
	if err := json.Unmarshal(file.Rows[0], &unknown); err != nil {
		t.Fatal(err)
	}
	unknown["line"], unknown["product"] = 9, map[string]any{"handle": "no-such-product"}
	stray, _ := json.Marshal(unknown)
	var out []struct {
		result
		Field string `json:"field"`
		Error string `json:"error"`
	}
	rt.call("POST", "/import", batch(t, append(file.Rows, json.RawMessage(stray)), "approve", false), 200, &out)
	if len(out) != 3 || out[0].Outcome != "created" || out[1].Outcome != "created" || out[2].Outcome != "invalid" || out[2].Line != 9 || out[2].Field != "product" || out[2].Error == "" {
		t.Fatalf("batch with an unknown product: %+v", out)
	}
	rt.call("POST", "/import", `{"rows":[]}`, 422, nil)
}

func TestReviewSettingsAreVersioned(t *testing.T) {
	rt, _ := newRoutes(t)
	var s struct {
		Enabled    bool              `json:"enabled"`
		DelayDays  int               `json:"delay_days"`
		Version    int64             `json:"version"`
		Deliveries []json.RawMessage `json:"deliveries"`
	}
	rt.call("GET", "/settings", "", 200, &s)
	if s.Version < 1 || s.Deliveries == nil {
		t.Fatalf("initial settings: %+v", s)
	}
	first := s.Version
	rt.call("PUT", "/settings", `{"enabled":true,"delay_days":9,"reminder_days":3,"version":`+itoa(first)+`}`, 200, &s)
	if !s.Enabled || s.DelayDays != 9 || s.Version == first {
		t.Fatalf("saved settings: %+v", s)
	}
	rt.call("PUT", "/settings", `{"enabled":false,"delay_days":9,"version":`+itoa(first)+`}`, 409, nil)
	rt.call("PUT", "/settings", `{"enabled":true,"delay_days":0,"version":`+itoa(s.Version)+`}`, 422, nil)
	rt.call("POST", "/deliveries/"+strings.Repeat("a", 64)+"/acknowledge", "", 200, &s)
	if s.Deliveries == nil || len(s.Deliveries) != 0 {
		t.Fatalf("deliveries after an acknowledgement: %+v", s)
	}
	rt.call("POST", "/deliveries/not-an-operation/acknowledge", "", 422, nil)
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }
