package orders

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/domain/downloads"
	"tabcommerce.io/platform/pgtest"
)

func TestOrderAttachmentsAPI(t *testing.T) {
	t.Setenv("ASSETS_DIR", t.TempDir()+"/assets")
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	var order int64
	if err := db.QueryRow(t.Context(), "INSERT INTO commerce.orders(order_state) VALUES('processing') RETURNING id").Scan(&order); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	NewHandler(module.New(module.Deps{DB: db})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	user, key := uuid.New(), uuid.NewString()
	path := fmt.Sprintf("/api/v1/orders/%d/attachments", order)
	send := func(scope, method, suffix, content string, want int) []byte {
		t.Helper()
		var b bytes.Buffer
		ct := "application/json"
		if method == "POST" && suffix == "" {
			form := multipart.NewWriter(&b)
			p, _ := form.CreateFormFile("file", "example.pdf")
			p.Write([]byte(content))
			form.Close()
			ct = form.FormDataContentType()
		} else {
			b.WriteString(content)
		}
		ctx := identity.WithAccess(t.Context(), accounts.Access{StoreID: store, UserID: user, Role: "staff", Permissions: []string{scope}})
		req := httptest.NewRequest(method, path+suffix, &b).WithContext(ctx)
		req.Header.Set("Content-Type", ct)
		req.Header.Set("X-Merqa-Idempotency-Key", key)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", method, suffix, rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.order_lines(order_id,id,customization) VALUES($1,1,'[{"value":"design.pdf","body":"ZmlsZQ==","file":true}]')`, order); err != nil {
		t.Fatal(err)
	}
	attachmentsPath := path
	path = fmt.Sprintf("/api/v1/orders/%d/lines/1/artwork/", order)
	send("products.read", "GET", "0", "", 403)
	if got := string(send("orders.read", "GET", "0", "", 200)); got != "file" {
		t.Fatalf("download: %q", got)
	}
	path = attachmentsPath
	body := "%PDF-1.4\nfile\n%%EOF"
	send("orders.read", "POST", "", body, 403)
	send("orders.write", "POST", "", "bad", 422)
	var result struct{ Data downloads.Attachment }
	raw := send("orders.write", "POST", "", body, 200)
	if err := json.Unmarshal(raw, &result); err != nil || result.Data.ID == uuid.Nil || result.Data.Visible {
		t.Fatalf("%s %v", raw, err)
	}
	if !bytes.Equal(send("orders.write", "POST", "", body, 200), raw) {
		t.Fatal("duplicate upload")
	}
	suffix := "/" + result.Data.ID.String()
	edit := fmt.Sprintf(`{"key":"%s","name":"Artwork","visible":true,"revision":1,"action":"edit"}`, uuid.NewString())
	send("orders.read", "POST", suffix, edit, 403)
	send("orders.write", "POST", suffix, edit, 200)
	send("orders.write", "POST", suffix, edit, 200)
	send("products.read", "GET", suffix+"/2", "", 403)
	if got := send("orders.read", "GET", suffix+"/2", "", 200); string(got) != body {
		t.Fatal(string(got))
	}
	send("orders.read", "GET", "", "", 200)
}
