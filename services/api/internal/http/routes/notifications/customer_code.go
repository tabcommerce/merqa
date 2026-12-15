package notifications

import (
	"bytes"
	"crypto/hmac"
	"encoding/json"
	"io"
	"net/http"
	"time"

	module "tabcommerce.io/api/internal/modules/notifications"
	domain "tabcommerce.io/domain/notifications"
)

// CustomerCodeHandler is a fixed-template service-to-service delivery, not
// part of the merchant Admin or public app APIs. Neither headers nor body are logged.
func CustomerCodeHandler(service *module.Service, key string, now func() time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2048))
		if err != nil {
			w.WriteHeader(400)
			return
		}
		mac := domain.CustomerLetterMAC(key, raw)
		if mac == "" || !hmac.Equal([]byte(mac), []byte(r.Header.Get("X-Merqa-Letter"))) {
			w.WriteHeader(403)
			return
		}
		var l domain.CustomerLetter
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if dec.Decode(&l) != nil || dec.Decode(&struct{}{}) != io.EOF || !l.Valid(now()) {
			w.WriteHeader(400)
			return
		}
		if err := service.CustomerCode(r.Context(), l); err != nil {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
