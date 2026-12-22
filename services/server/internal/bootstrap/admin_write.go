package bootstrap

import (
	"net/http"
	"regexp"
	"strings"
)

// Match decoded routes. Payment status checks also use POST.
var sensitiveWrite = regexp.MustCompile(`^/api/v1/(integrations(/[^/]+/rotate)?|payment-enrollments/[^/]+/[^/]+/(start|finish|activate|disable|revoke))/?$`)

func (s *singleOrigin) allowAdminWrite(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS" || !strings.HasPrefix(r.URL.Path, "/api/v1/") {
		return true
	}
	sessions := r.CookiesNamed(s.cookieName("merqa_session"))
	if len(sessions) == 0 {
		return true
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != s.origin || origin == "" && r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		w.WriteHeader(http.StatusForbidden)
		return false
	}
	if r.Method != "POST" || !sensitiveWrite.MatchString(r.URL.Path) {
		return true
	}
	username, password, ok := r.BasicAuth()
	r.Header.Del("Authorization")
	if len(sessions) == 1 && ok && username == "confirm" && len(password) > 0 && len(password) <= 1024 && s.confirm != nil && s.confirm(r.Context(), sessions[0].Value, password) == nil {
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`{"error":{"code":"reauth_required","message":"Confirm your account password to continue."}}`))
	return false
}
