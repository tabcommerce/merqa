package paymentledger

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	domain "tabcommerce.io/domain/payments"
)

type ReplaceCardHandler struct {
	Storefront ed25519.PublicKey
	Replace    func(context.Context, domain.ReplaceCardRequest) error
}

func (h ReplaceCardHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if len(h.Storefront) != ed25519.PublicKeySize || h.Replace == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Signature ")
	sig, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if !ok || err != nil || len(sig) != ed25519.SignatureSize || r.Method != http.MethodPost || r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || !ed25519.Verify(h.Storefront, body, sig) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var in domain.ReplaceCardRequest
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(&struct{}{}) != io.EOF || in.Audience != domain.ReplaceCardAudience ||
		in.Contract == uuid.Nil || in.CustomerID < 1 || in.Version < 1 || in.Admission.Request == uuid.Nil || in.Admission.Source == ([32]byte{}) || !validCheckoutTender("stripe", in.Method) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if err := h.Replace(r.Context(), in); err != nil {
		w.WriteHeader(http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
