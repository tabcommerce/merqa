package paymentledger_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	routes "tabcommerce.io/api/internal/http/routes/paymentledger"
	domain "tabcommerce.io/domain/payments"
)

func TestReplaceCardAudienceAndSigner(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	_, foreign, _ := ed25519.GenerateKey(nil)
	called := 0
	handler := routes.ReplaceCardHandler{Storefront: pub, Replace: func(ctx context.Context, in domain.ReplaceCardRequest) error { called++; return nil }}
	for _, tc := range []struct {
		audience string
		key      ed25519.PrivateKey
		status   int
	}{
		{domain.CheckoutAudience, key, http.StatusForbidden},
		{domain.ReplaceCardAudience, foreign, http.StatusForbidden},
		{domain.ReplaceCardAudience, key, http.StatusNoContent},
	} {
		in := domain.ReplaceCardRequest{Audience: tc.audience, Contract: uuid.New(), CustomerID: 8, Version: 9, Method: "pm_abc", Admission: domain.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{1}}}
		body, _ := json.Marshal(in)
		req := httptest.NewRequest(http.MethodPost, domain.ReplaceCardPath, bytes.NewReader(body))
		req.Header.Set("Authorization", "Signature "+base64.RawURLEncoding.EncodeToString(ed25519.Sign(tc.key, body)))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.status || w.Body.Len() != 0 {
			t.Fatal(w.Code)
		}
	}
	if called != 1 {
		t.Fatal("unauthorized setup")
	}
}
