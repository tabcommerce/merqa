package oauth

import (
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"

	"tabcommerce.io/api/internal/modules/externalapps"
	"tabcommerce.io/platform/clientip"
)

const RevokePath = "/api/oauth/revoke"

func revokeForm(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" {
		return "", "", false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
	if err != nil {
		return "", "", false
	}
	fields, err := url.ParseQuery(string(body))
	return fields.Get("client_id"), fields.Get("token"), err == nil && len(fields) == 2 && len(fields["client_id"]) == 1 && len(fields["token"]) == 1
}

func RevokeHandler(s *externalapps.Service, ip clientip.Resolver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		client, token, ok := revokeForm(w, r)
		if !ok || !s.ValidRevocation(client, token) {
			oauthError(w, 400, "invalid_request", "Invalid revocation request.")
			return
		}
		if retry := s.OAuthRetryAfter(ip.RequestKey(r)); retry > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(retry))
			oauthError(w, 429, "temporarily_unavailable", "Too many requests.")
			return
		}
		if err := s.Revoke(r.Context(), client, token); err != nil {
			oauthError(w, 503, "temporarily_unavailable", "Revocation unavailable.")
			return
		}
		_, _ = w.Write([]byte("{}"))
	}
}
