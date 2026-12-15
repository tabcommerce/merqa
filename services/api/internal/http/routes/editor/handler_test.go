package editor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/editor"
	"tabcommerce.io/api/internal/modules/themes"
	platformhttp "tabcommerce.io/platform/http"
)

func TestEditorContextLocalizesSchema(t *testing.T) {
	storeID, themeID := uuid.New(), uuid.New()
	svc := editor.New(editor.Deps{
		PreviewOrigin: "http://{token}.preview.test",
		Documents: func(_ context.Context, store, id uuid.UUID) (themes.Theme, []themes.Document, error) {
			if store != storeID || id != themeID {
				return themes.Theme{}, nil, themes.ErrNotFound
			}
			return themes.Theme{ID: id}, []themes.Document{
				{Path: "sections/hero.liquid", Content: []byte(`{% schema %}{"name":"t:names.hero"}{% endschema %}`)},
				{Path: "locales/en.default.schema.json", Content: []byte(`{"names":{"hero":"Hero banner"}}`)},
				{Path: "locales/zh-CN.schema.json", Content: []byte(`{"names":{"hero":"主视觉"}}`)},
			}, nil
		},
	})
	router := chi.NewRouter()
	NewHandler(svc).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	for _, tc := range []struct{ query, member, name string }{
		{"", "", "Hero banner"}, {"?locale=", "", "Hero banner"}, {"?locale=zh-CN", "", "主视觉"}, {"?locale=zh_CN", "", "主视觉"}, {"?locale=fr", "", "Hero banner"},
		// Without one, the member's Admin language decides.
		{"", "zh-CN", "主视觉"}, {"", "fr", "Hero banner"}, {"?locale=en", "zh-CN", "Hero banner"},
	} {
		t.Run(tc.query+"/"+tc.member, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/themes/"+themeID.String()+"/editor"+tc.query, nil)
			req = req.WithContext(identity.WithAccess(req.Context(), accounts.Access{UserID: uuid.New(), StoreID: storeID, Role: "owner", Locale: tc.member}))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			var out platformhttp.Envelope[Context]
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if got := out.Data.SectionSchemas["hero"].Name; got != tc.name {
				t.Fatalf("hero name = %q, want %q", got, tc.name)
			}
		})
	}
}
