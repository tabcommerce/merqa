package cart

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCustomerCookie(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	session := "ann@example.test|1800100000|tok en|mac"
	for _, c := range []Cookies{{}, {Secure: true}} {
		remembered := c.CustomerCookie(session, now.Unix()+14*86400, true, now)
		browser := c.CustomerCookie(session, now.Unix()+2*86400, false, now)
		cleared := c.CustomerCookie("", 0, false, now)
		for _, want := range []string{"HttpOnly", "SameSite=Lax", "Path=/", "Max-Age=1209600"} {
			if !strings.Contains(remembered, want) {
				t.Errorf("remembered %q lacks %s", remembered, want)
			}
		}
		if strings.Contains(browser, "Max-Age") || !strings.Contains(cleared, "Max-Age=0") || c.Secure != strings.Contains(remembered, "Secure") ||
			c.Secure != strings.HasPrefix(remembered, "__Host-merqa_customer=") {
			t.Errorf("browser %q cleared %q remembered %q", browser, cleared, remembered)
		}
		r := &http.Request{Header: http.Header{"Cookie": {strings.SplitN(remembered, ";", 2)[0]}}}
		if got := c.AccountSession(r); got != session {
			t.Errorf("round trip %q", got)
		}
		if got := c.AccountSession(&http.Request{Header: http.Header{"Cookie": {c.customerName() + "=%%%"}}}); got != "" {
			t.Errorf("garbage cookie read as %q", got)
		}
	}
}

func TestPreviewCartIsolation(t *testing.T) {
	c := Cookies{Secure: true, PreviewKey: []byte("test-secret")}
	for _, tc := range []struct{ session, change, want string }{{"one", "", "draft"}, {"two", "", ""}, {"one", "tampered", ""}} {
		r, _ := http.NewRequest("GET", "https://shop.test:9443/", nil)
		r.AddCookie(&http.Cookie{Name: c.name(), Value: "live"})
		cookie := c.PreviewCart("one", "draft")
		cookie.Value += tc.change
		r.AddCookie(cookie)
		c.IsolatePreview(r, tc.session)
		if got := c.Token(r); got != tc.want {
			t.Errorf("%s: got %q", tc.session, got)
		}
	}
}
