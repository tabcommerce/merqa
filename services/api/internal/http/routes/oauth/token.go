package oauth

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"tabcommerce.io/api/internal/modules/externalapps"
	"tabcommerce.io/platform/clientip"
)

const TokenPath = "/api/oauth/token"

const TokenExchangeGrant = "urn:ietf:params:oauth:grant-type:token-exchange"

type tokenInput struct {
	externalapps.TokenRequest
	online *externalapps.OnlineRequest
}

// Only token exchange accepts an Authorization header. Cookies and query
// parameters never supply credentials.
func tokenForm(w http.ResponseWriter, r *http.Request) (tokenInput, bool) {
	var in tokenInput
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" {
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
	auth := r.Header.Values("Authorization")
	if fields.Get("grant_type") == TokenExchangeGrant {
		if len(fields) != 5 || len(auth) != 1 || fields.Get("subject_token_type") != "urn:ietf:params:oauth:token-type:id_token" || fields.Get("requested_token_type") != "urn:ietf:params:oauth:token-type:access_token" {
			return in, false
		}
		scheme, token, ok := strings.Cut(auth[0], " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") {
			return in, false
		}
		in.online = &externalapps.OnlineRequest{ClientID: fields.Get("client_id"), IDToken: fields.Get("subject_token"), AccessToken: token}
		return in, true
	}
	if len(auth) > 1 || r.Header.Get("Authorization") != "" {
		return in, false
	}
	count := len(fields)
	if fields.Has("resource") {
		count--
	}
	in.TokenRequest = externalapps.TokenRequest{Resource: fields.Get("resource"), GrantType: fields.Get("grant_type"), ClientID: fields.Get("client_id"), Code: fields.Get("code"), CodeVerifier: fields.Get("code_verifier"), RedirectURI: fields.Get("redirect_uri"), RefreshToken: fields.Get("refresh_token")}
	return in, in.GrantType == "authorization_code" && count == 5 || in.GrantType == "refresh_token" && count == 3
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
		if !ok || (in.online == nil && !s.ValidTokenRequest(in.TokenRequest)) || (in.online != nil && !s.ValidOnlineRequest(*in.online)) {
			oauthError(w, 400, "invalid_request", "Invalid token request.")
			return
		}
		if retry := s.OAuthRetryAfter(ip.RequestKey(r)); retry > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(retry))
			oauthError(w, 429, "temporarily_unavailable", "Too many requests.")
			return
		}
		var p any
		var err error
		if in.online != nil {
			p, err = s.ExchangeOnline(r.Context(), *in.online)
		} else {
			p, err = s.Token(r.Context(), in.TokenRequest)
		}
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
