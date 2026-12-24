package oauth

import (
	"net/http/httptest"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/modules/externalapps"
	"tabcommerce.io/platform/clientip"
)

func TestAppSessionForm(t *testing.T) {
	h := AppSessionHandler(externalapps.New(nil, "https://admin.test", nil), clientip.Resolver{})
	code := strings.Repeat("a", 42) + "A"
	body := "action=exchange&client_id=https://example.com/client&nonce=" + code + "&credential=" + code
	auth := "Bearer mq_at_" + code
	for _, tc := range []struct{ suffix, body, authorization, want string }{
		{"", body, auth, "invalid_grant"},
		{"", body, "", "invalid_request"},
		{"?credential=secret", body, auth, "invalid_request"},
		{"", body + "&action=introspect", auth, "invalid_request"},
		{"", body + "&extra=value", auth, "invalid_request"},
		{"", body, "Bearer mq_rt_" + code, "invalid_request"},
		{"", body, "Basic " + code, "invalid_request"},
		{"", "action=exchange", auth, "invalid_request"},
	} {
		r := httptest.NewRequest("POST", AppSessionPath+tc.suffix, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Cookie", "merqa_session=ignored")
		r.Header.Set("Authorization", tc.authorization)
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != 400 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" || !strings.Contains(w.Body.String(), tc.want) || strings.Contains(w.Body.String(), code) {
			t.Fatal(w.Code, tc.want)
		}
	}
}
