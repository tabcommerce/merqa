package oauth

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"

	"tabcommerce.io/api/internal/modules/externalapps"
	"tabcommerce.io/platform/clientip"
)

const TokenPath = "/api/oauth/token"

// Parse the body alone. No cookie, URL parameter or Authorization header can
// supply or override a credential. The bound allows percent-encoded metadata.
func tokenForm(w http.ResponseWriter, r *http.Request) (externalapps.TokenRequest, bool) {
	var in externalapps.TokenRequest
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" {
		return in, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if err != nil {
		return in, false
	}
	fields, err := url.ParseQuery(string(body))
	if err != nil {
		return in, false
	}
	for _, vs := range fields {
		if len(vs) != 1 || vs[0] == "" {
			return in, false
		}
	}
	in = externalapps.TokenRequest{GrantType: fields.Get("grant_type"), ClientID: fields.Get("client_id"), Code: fields.Get("code"), CodeVerifier: fields.Get("code_verifier"), RedirectURI: fields.Get("redirect_uri"), RefreshToken: fields.Get("refresh_token")}
	return in, in.GrantType == "authorization_code" && len(fields) == 5 || in.GrantType == "refresh_token" && len(fields) == 3
}

func oauthError(w http.ResponseWriter, status int, code, description string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": description})
}

func TokenHandler(s *externalapps.Service, ip clientip.Resolver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Content-Type", "application/json")
		in, ok := tokenForm(w, r)
		if !ok || !s.ValidTokenRequest(in) {
			oauthError(w, 400, "invalid_request", "Invalid token request.")
			return
		}
		if retry := s.OAuthRetryAfter(ip.RequestKey(r)); retry > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(retry))
			oauthError(w, 429, "temporarily_unavailable", "Too many requests.")
			return
		}
		p, err := s.Token(r.Context(), in)
		switch {
		case errors.Is(err, externalapps.ErrInvalidGrant):
			oauthError(w, 400, "invalid_grant", "Invalid grant.")
		case err != nil:
			oauthError(w, 503, "temporarily_unavailable", "Token service unavailable.")
		default:
			_ = json.NewEncoder(w).Encode(p)
		}
	}
}
