package oauth

import (
	"net/http/httptest"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/modules/externalapps"
	"tabcommerce.io/platform/clientip"
)

func TestOnlineExchangeForm(t *testing.T) {
	h := TokenHandler(externalapps.New(nil, "https://admin.test", nil), clientip.Resolver{})
	code := strings.Repeat("a", 42) + "A"
	body := "grant_type=" + TokenExchangeGrant + "&client_id=https://example.com/client&subject_token_type=urn:ietf:params:oauth:token-type:id_token&requested_token_type=urn:ietf:params:oauth:token-type:access_token&subject_token=" + code + ".a.b"
	auth := "Bearer mq_at_" + code
	for _, tc := range []struct{ suffix, body, authorization, want string }{
		{"", body, "", "invalid_request"},
		{"?credential=secret", body, auth, "invalid_request"},
		{"", body + "&subject_token=duplicate", auth, "invalid_request"},
		{"", body + "&extra=value", auth, "invalid_request"},
		{"", body, "Bearer mq_rt_" + code, "invalid_request"},
		{"", body, "Basic " + code, "invalid_request"},
		{"", "action=exchange", auth, "invalid_request"},
	} {
		r := httptest.NewRequest("POST", TokenPath+tc.suffix, strings.NewReader(tc.body))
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
