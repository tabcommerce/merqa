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

const AppSessionPath = "/api/oauth/app-session"

func appSessionForm(w http.ResponseWriter, r *http.Request) (externalapps.AppSessionRequest, bool) {
	var in externalapps.AppSessionRequest
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" || len(r.Header.Values("Authorization")) != 1 {
		return in, false
	}
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return in, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
	if err != nil {
		return in, false
	}
	fields, err := url.ParseQuery(string(body))
	if err != nil || len(fields) != 4 {
		return in, false
	}
	for _, values := range fields {
		if len(values) != 1 || values[0] == "" {
			return in, false
		}
	}
	return externalapps.AppSessionRequest{
		Action: fields.Get("action"), Credential: fields.Get("credential"), ClientID: fields.Get("client_id"), Nonce: fields.Get("nonce"), AccessToken: token,
	}, true
}

func AppSessionHandler(s *externalapps.Service, ip clientip.Resolver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Content-Type", "application/json")
		in, ok := appSessionForm(w, r)
		if !ok || !s.ValidAppSessionRequest(in) {
			oauthError(w, 400, "invalid_request", "Invalid app session request.")
			return
		}
		if retry := s.OAuthRetryAfter(ip.RequestKey(r)); retry > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(retry))
			oauthError(w, 429, "temporarily_unavailable", "Too many requests.")
			return
		}
		out, err := s.AppSession(r.Context(), in)
		switch {
		case errors.Is(err, externalapps.ErrInvalidGrant):
			oauthError(w, 400, "invalid_grant", "Invalid app login.")
		case err != nil:
			oauthError(w, 503, "temporarily_unavailable", "App login unavailable.")
		default:
			_ = json.NewEncoder(w).Encode(out)
		}
	}
}
