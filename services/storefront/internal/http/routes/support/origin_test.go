package support

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	model "tabcommerce.io/domain/support"
	"tabcommerce.io/platform/pgtest"
)

func TestStorefrontOrigin(t *testing.T) {
	db := pgtest.PristinePool(t)
	s := model.New(db, t.TempDir())
	post := send(s, func(r *http.Request) string { return "client" })
	cookie := &http.Cookie{Value: uuid.NewString()}
	session := visitorSession{store: uuid.New()}
	key := session.sendPrefix(cookie.Value) + "one"
	for _, tc := range []struct {
		origin string
		code   int
	}{
		{`{"product_id":"7","language":"es"}`, 200},
		{`{"product_id":"7","language":"en"}`, 409},
		{`{"customer_id":"123"}`, 400},
		{`{"product_id":"007"}`, 400},
	} {
		r := httptest.NewRequest("POST", path, strings.NewReader(`{"text":"Size?","idempotency_key":"`+key+`","origin":`+tc.origin+"}"))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		post(w, r, cookie, session)
		if w.Code != tc.code || strings.Contains(w.Body.String(), "product_id") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	page, err := s.Lookup(t.Context(), model.Lookup{ProductID: "7", Language: "es"})
	if err != nil || len(page.Items) != 1 {
		t.Fatal(page, err)
	}
}

func TestVisitorAttachmentOrigin(t *testing.T) {
	for _, tc := range []struct {
		origin string
		valid  bool
	}{
		{`{"market":"eu","product_id":"7","variant_id":"100"}`, true},
		{`{"customer_id":"123"}`, false},
		{`{"market":"eu"}{}`, false},
	} {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if err := form.WriteField("origin", tc.origin); err != nil {
			t.Fatal(err)
		}
		part, err := form.CreateFormFile("file", "a.jpg")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write([]byte("file")); err != nil {
			t.Fatal(err)
		}
		if err = form.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", path, &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		in, err := attachment(r)
		if (err == nil) != tc.valid || tc.valid && (in.Origin == nil || in.Origin.VariantID != "100") {
			t.Fatal(in.Origin, err)
		}
	}
}
