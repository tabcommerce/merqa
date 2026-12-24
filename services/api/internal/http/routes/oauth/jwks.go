package oauth

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"tabcommerce.io/api/internal/modules/externalapps"
)

const JWKSPath = "/api/oauth/jwks"

func JWKSHandler(s *externalapps.Service) http.HandlerFunc {
	// One handler belongs to one issuer. Cache only the serialized public keys.
	// Serialize cold reads and briefly back off on failure to bound anonymous work.
	var mu sync.Mutex
	var document []byte
	var until time.Time
	current := func(r *http.Request) []byte {
		mu.Lock()
		defer mu.Unlock()
		if time.Now().Before(until) {
			return document
		}
		keys, err := s.JWKS(r.Context())
		if err == nil {
			document, err = json.Marshal(keys)
		}
		if err != nil {
			document = nil
			until = time.Now().Add(time.Second)
		} else {
			until = time.Now().Add(time.Minute)
		}
		return document
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		data := current(r)
		if data == nil {
			w.Header().Set("Cache-Control", "no-store")
			oauthError(w, 503, "temporarily_unavailable", "Signing keys unavailable.")
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=60")
		_, _ = w.Write(data)
	}
}
