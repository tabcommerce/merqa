package publicapi

import (
	"bytes"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/platform/pgtest"
)

func TestOwnerAttachmentAPI(t *testing.T) {
	t.Setenv("ASSETS_DIR", t.TempDir()+"/assets")
	db := pgtest.Pool(t)
	ctx := t.Context()
	store, user := pgtest.Store(t, db), uuid.New()
	for _, q := range []string{
		`INSERT INTO users(id,email,name,password_hash) VALUES($1,'owner@example.test','Owner','test')`,
		`INSERT INTO memberships(user_id,role) VALUES($1,'owner')`,
	} {
		if _, e := db.Exec(ctx, q, user); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := db.Exec(ctx, `INSERT INTO commerce.orders(id,order_state) VALUES(2,'processing')`); e != nil {
		t.Fatal(e)
	}
	tokens := integrations.New(integrations.Deps{DB: db, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	router := chi.NewRouter()
	NewHandler(tokens, nil, nil, nil, nil).WithOrders(orders.New(orders.Deps{DB: db})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	for _, scopes := range [][]string{{"orders.read"}, {"orders.write"}, {"orders.read", "orders.write"}} {
		made, e := tokens.Create(ctx, user, store, integrations.CreateRequest{ID: uuid.New(), Name: strings.Join(scopes, " "), Scopes: scopes, ExpiresAt: time.Now().Add(48 * time.Hour)})
		if e != nil {
			t.Fatal(e)
		}
		key := uuid.NewString()
		for _, method := range []string{"POST", "POST", "GET"} {
			var b bytes.Buffer
			form := multipart.NewWriter(&b)
			if method == "POST" {
				part, _ := form.CreateFormFile("file", "spec.pdf")
				part.Write([]byte("%PDF-1.4\nproof\n%%EOF"))
				form.Close()
			}
			req := httptest.NewRequest(method, "/api/public/v1/orders/2/attachments", &b)
			req.Header.Set("Authorization", "Bearer "+made.Token)
			req.Header.Set("X-Merqa-Idempotency-Key", key)
			if method == "POST" {
				req.Header.Set("Content-Type", form.FormDataContentType())
			}
			r := httptest.NewRecorder()
			router.ServeHTTP(r, req)
			if len(scopes) == 1 {
				if r.Code != 403 {
					t.Fatalf("permitted %v: %d %s", scopes, r.Code, r.Body.String())
				}
			} else if r.Code != 200 || strings.Count(r.Body.String(), "integration:"+made.Credential.ID.String()) != 1 {
				t.Fatalf("%s: %d %s", method, r.Code, r.Body.String())
			}
		}
	}
}
