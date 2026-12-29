package customdata

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

type vatTransport func(*http.Request) (*http.Response, error)

func (f vatTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func vatResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func vatTestChecker(t *testing.T, transport vatTransport) VATChecker {
	t.Helper()
	t.Setenv("MERQA_HMRC_CLIENT_ID", "sample-id")
	t.Setenv("MERQA_HMRC_CLIENT_SECRET", "sample-secret")
	checker := DefaultVATChecker().(*vatChecker)
	checker.client.Transport = transport
	return checker
}

func TestCompanyVATLocalDecisions(t *testing.T) {
	checker := vatTestChecker(t, func(*http.Request) (*http.Response, error) { t.Fatal("unexpected external call"); return nil, nil })
	for _, tc := range []struct{ country, number, want string }{
		{"US", "GB123456789", "not_applicable"}, {"CH", "123", "not_applicable"}, {"", "123", "not_applicable"},
		{"DE", "", "not_applicable"}, {"GB", "gb123", "invalid"}, {"GB", "123456789/", "invalid"},
		{"FR", "../../", "invalid"}, {"DE", "DE12<id>", "invalid"}, {"DE", "DE", "invalid"}, {"GB", "123456789?x=y", "invalid"},
	} {
		got, err := checker.Check(t.Context(), tc.country, tc.number)
		if got != tc.want || err != nil {
			t.Errorf("%s %q: %s %v", tc.country, tc.number, got, err)
		}
	}
	if !VATApplicable(" gr ") || !VATApplicable("gb") || VATApplicable("NO") {
		t.Error("VAT jurisdiction mismatch")
	}
}

func TestCompanyVATVIES(t *testing.T) {
	for _, tc := range []struct{ country, input, code, number string }{
		{" gr ", "el 123-456-789", "EL", "123456789"}, {"DE", "123.456.789", "DE", "123456789"},
		{"GB", "xi 123 456 789", "XI", "123456789"}, {"IE", "IE1+23456A", "IE", "1+23456A"},
	} {
		checker := vatTestChecker(t, func(r *http.Request) (*http.Response, error) {
			body, err := io.ReadAll(r.Body)
			if err != nil || r.URL.String() != "https://ec.europa.eu/taxation_customs/vies/services/checkVatService" || r.Method != "POST" || r.Header.Get("Authorization") != "" || !strings.Contains(string(body), "<countryCode>"+tc.code+"</countryCode>") || !strings.Contains(string(body), "<vatNumber>"+tc.number+"</vatNumber>") {
				t.Fatalf("wrong VIES request for %s", tc.code)
			}
			return vatResponse(200, vatEnvelope(fmt.Sprintf("<countryCode>%s</countryCode><vatNumber>%s</vatNumber><valid>true</valid>", tc.code, tc.number))), nil
		})
		if got, err := checker.Check(t.Context(), tc.country, tc.input); got != "valid" || err != nil {
			t.Fatalf("%s: %s %v", tc.code, got, err)
		}
	}
}

func vatEnvelope(fields string) string {
	return `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><checkVatResponse xmlns="urn:ec.europa.eu:taxud:vies:services:checkVat:types">` + fields + `</checkVatResponse></s:Body></s:Envelope>`
}

func TestCompanyVATVIESFailures(t *testing.T) {
	const echo = "<countryCode>DE</countryCode><vatNumber>123456789</vatNumber>"
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{200, vatEnvelope(echo + "<valid>false</valid>"), "invalid"},
		{200, vatEnvelope(echo), "unavailable"},
		{200, vatEnvelope("<countryCode>DE</countryCode><vatNumber>999</vatNumber><valid>true</valid>"), "unavailable"},
		{503, vatEnvelope(echo + "<valid>true</valid>"), "unavailable"},
		{500, "<Fault>MS_UNAVAILABLE</Fault>", "unavailable"},
		{200, "not XML", "unavailable"},
		{200, vatEnvelope(echo+"<valid>true</valid>") + strings.Repeat(" ", 100000), "unavailable"},
	} {
		checker := vatTestChecker(t, func(r *http.Request) (*http.Response, error) { return vatResponse(tc.status, tc.body), nil })
		if got, err := checker.Check(t.Context(), "DE", "DE123456789"); got != tc.want || (err != nil) != (got == "unavailable") {
			t.Errorf("status %d: %s %v", tc.status, got, err)
		}
	}
}

func TestCompanyVATHMRC(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{200, `{"target":{"vatNumber":"123456789"}}`, "valid"},
		{200, `{"target":{"vatNumber":"333333333"}}`, "unavailable"},
		{404, `{"code":"NOT_FOUND"}`, "invalid"},
		{404, `{"code":"MATCHING_RESOURCE_NOT_FOUND"}`, "unavailable"},
		{401, `{"code":"INVALID_CREDENTIALS"}`, "unavailable"},
		{429, `{"code":"TOO_MANY_REQUESTS"}`, "unavailable"},
		{500, `{"message":"sample-secret"}`, "unavailable"},
	} {
		calls := 0
		checker := vatTestChecker(t, func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Scheme != "https" || r.URL.Host != "api.service.hmrc.gov.uk" || r.URL.RawQuery != "" {
				t.Fatal("unexpected destination")
			}
			if calls == 1 {
				if r.Method != "POST" || r.URL.Path != "/oauth/token" || r.Header.Get("Authorization") != "" || r.FormValue("client_id") != "sample-id" || r.FormValue("client_secret") != "sample-secret" || r.FormValue("scope") != "read:vat" || r.FormValue("grant_type") != "client_credentials" {
					t.Fatal("unexpected token request")
				}
				return vatResponse(200, `{"access_token":"sample-token","token_type":"bearer","expires_in":14400}`), nil
			}
			if calls != 2 || r.Method != "GET" || r.URL.Path != "/organisations/vat/check-vat-number/lookup/123456789" || r.Header.Get("Accept") != "application/vnd.hmrc.2.0+json" || r.Header.Get("Authorization") != "Bearer sample-token" {
				t.Fatal("unexpected HMRC lookup")
			}
			return vatResponse(tc.status, tc.body), nil
		})
		got, err := checker.Check(t.Context(), "GB", "gb123 456 789")
		if calls != 2 || got != tc.want || (err != nil) != (got == "unavailable") || strings.Contains(fmt.Sprint(err), "sample-") {
			t.Errorf("status %d: %s %v", tc.status, got, err)
		}
	}
}

func TestCompanyVATUnavailableDoesNotExposeCredentials(t *testing.T) {
	for _, failure := range []error{context.DeadlineExceeded, &net.DNSError{IsNotFound: true, Name: "missing.example"}, fmt.Errorf("sample-secret 123456789")} {
		checker := vatTestChecker(t, func(r *http.Request) (*http.Response, error) {
			if _, ok := r.Context().Deadline(); !ok {
				t.Fatal("unbounded request")
			}
			return nil, failure
		})
		got, err := checker.Check(t.Context(), "GB", "123456789")
		if got != "unavailable" || err == nil || strings.Contains(err.Error(), "sample-") || strings.Contains(err.Error(), "123456789") {
			t.Fatal("unsafe error")
		}
	}
	calls := 0
	checker := vatTestChecker(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if calls > 1 {
			t.Fatal("redirect followed")
		}
		resp := vatResponse(307, "")
		resp.Header.Set("Location", "https://redirect.example/")
		return resp, nil
	})
	if got, err := checker.Check(t.Context(), "GB", "123456789"); got != "unavailable" || err == nil || calls != 1 {
		t.Fatal("expected redirect refusal")
	}
	t.Setenv("MERQA_HMRC_CLIENT_SECRET", "")
	missing := DefaultVATChecker().(*vatChecker)
	missing.client.Transport = vatTransport(func(*http.Request) (*http.Response, error) { t.Fatal("sent incomplete credentials"); return nil, nil })
	if got, err := missing.Check(t.Context(), "GB", "123456789"); got != "unavailable" || err == nil {
		t.Fatal("missing credentials must not reject the buyer")
	}
}

func TestCompanyVATHMRCReusesTokenUntilRejected(t *testing.T) {
	grants, lookups := 0, 0
	checker := vatTestChecker(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/oauth/token" {
			grants++
			return vatResponse(200, fmt.Sprintf(`{"access_token":"token-%d","token_type":"bearer","expires_in":14400}`, grants)), nil
		}
		lookups++
		if lookups == 2 {
			return vatResponse(401, `{"code":"INVALID_CREDENTIALS"}`), nil
		}
		if r.Header.Get("Authorization") != fmt.Sprintf("Bearer token-%d", grants) {
			t.Fatal("used stale token")
		}
		return vatResponse(200, `{"target":{"vatNumber":"123456789012"}}`), nil
	})
	for _, want := range []string{"valid", "unavailable", "valid"} {
		if got, err := checker.Check(t.Context(), "GB", "123456789012"); got != want || (err != nil) != (got == "unavailable") {
			t.Fatal(got, err)
		}
	}
	if grants != 2 || lookups != 3 {
		t.Fatalf("grants=%d, lookups=%d", grants, lookups)
	}
}
