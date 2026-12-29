package customdata

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/platform/publichttp"
)

// VATChecker checks a location's VAT registration before any database transaction.
// An unavailable registry never establishes whether a number is registered.
type VATChecker interface {
	Check(ctx context.Context, country, taxID string) (string, error)
}

type vatChecker struct {
	client           *http.Client
	clientID, secret string
	mu               sync.Mutex
	token            string
	expires          time.Time
}

// DefaultVATChecker uses fixed government endpoints and refuses redirects.
func DefaultVATChecker() VATChecker {
	return &vatChecker{client: publichttp.New(false), clientID: strings.TrimSpace(os.Getenv("MERQA_HMRC_CLIENT_ID")), secret: strings.TrimSpace(os.Getenv("MERQA_HMRC_CLIENT_SECRET"))}
}

// VATApplicable accepts the ISO country code of the company location.
func VATApplicable(country string) bool {
	country = strings.ToUpper(strings.TrimSpace(country))
	return country == "GB" || catalogstock.EUCountry(country)
}

var (
	viesNumber        = regexp.MustCompile(`^[A-Z0-9+*]{2,12}$`)
	ukNumber          = regexp.MustCompile(`^[0-9]{9}([0-9]{3})?$`)
	vatSeparators     = strings.NewReplacer(" ", "", "-", "", ".", "", "\u00a0", "")
	errVATUnavailable = errors.New("VAT registration check unavailable")
)

func (v *vatChecker) Check(ctx context.Context, country, taxID string) (string, error) {
	country = strings.ToUpper(strings.TrimSpace(country))
	taxID = strings.TrimSpace(taxID)
	if !VATApplicable(country) || taxID == "" {
		return "not_applicable", nil
	}
	if len(taxID) > 100 {
		return "invalid", nil
	}
	number := strings.ToUpper(vatSeparators.Replace(taxID))
	switch {
	case country == "GR":
		country = "EL"
	case country == "GB" && strings.HasPrefix(number, "XI"):
		country = "XI"
	}
	number = strings.TrimPrefix(number, country)
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if country == "GB" {
		if !ukNumber.MatchString(number) {
			return "invalid", nil
		}
		return v.hmrc(ctx, number)
	}
	if !viesNumber.MatchString(number) {
		return "invalid", nil
	}
	return v.vies(ctx, country, number)
}

// Avoid returning transport errors, URLs, or response bodies containing private data.
func (v *vatChecker) request(req *http.Request) (int, []byte) {
	resp, err := v.client.Do(req)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return 0, nil
	}
	return resp.StatusCode, data
}

func (v *vatChecker) vies(ctx context.Context, country, number string) (string, error) {
	// The country allowlist and the VIES number alphabet exclude XML metacharacters.
	body := `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><checkVat xmlns="urn:ec.europa.eu:taxud:vies:services:checkVat:types"><countryCode>` + country + `</countryCode><vatNumber>` + number + `</vatNumber></checkVat></s:Body></s:Envelope>`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://ec.europa.eu/taxation_customs/vies/services/checkVatService", strings.NewReader(body))
	if err != nil {
		return "unavailable", errVATUnavailable
	}
	req.Header.Set("Content-Type", "text/xml; charset=utf-8")
	req.Header.Set("SOAPAction", `""`)
	status, data := v.request(req)
	var reply struct {
		XMLName xml.Name `xml:"http://schemas.xmlsoap.org/soap/envelope/ Envelope"`
		Body    struct {
			Fault *struct {
				Reason string `xml:"faultstring"`
			} `xml:"Fault"`
			Result struct {
				Country string `xml:"countryCode"`
				Number  string `xml:"vatNumber"`
				Valid   *bool  `xml:"valid"`
			} `xml:"urn:ec.europa.eu:taxud:vies:services:checkVat:types checkVatResponse"`
		} `xml:"http://schemas.xmlsoap.org/soap/envelope/ Body"`
	}
	if xml.Unmarshal(data, &reply) != nil {
		return "unavailable", errVATUnavailable
	}
	if fault := reply.Body.Fault; fault != nil {
		if fault.Reason == "INVALID_INPUT" && (status == 500 || status == 200) {
			return "invalid", nil
		}
		return "unavailable", errVATUnavailable
	}
	result := reply.Body.Result
	if status != 200 || result.Valid == nil || result.Country != country || result.Number != number {
		return "unavailable", errVATUnavailable
	}
	if !*result.Valid {
		return "invalid", nil
	}
	return "valid", nil
}

const hmrcOrigin = "https://api.service.hmrc.gov.uk"

// Cache only the application token. Never retain registry responses or customer IDs.
func (v *vatChecker) hmrcToken(ctx context.Context) string {
	if v.clientID == "" || v.secret == "" {
		return ""
	}
	v.mu.Lock()
	token, expires := v.token, v.expires
	v.mu.Unlock()
	now := time.Now()
	if now.Before(expires) {
		return token
	}
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {"read:vat"}, "client_id": {v.clientID}, "client_secret": {v.secret}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hmrcOrigin+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	status, data := v.request(req)
	var auth struct {
		Token string `json:"access_token"`
		Type  string `json:"token_type"`
		TTL   int    `json:"expires_in"`
	}
	if status != 200 || json.Unmarshal(data, &auth) != nil || !strings.EqualFold(auth.Type, "bearer") || auth.Token == "" || auth.TTL <= 0 {
		return ""
	}
	if auth.TTL > 60 {
		v.mu.Lock()
		v.token = auth.Token
		v.expires = now.Add(time.Duration(min(auth.TTL, 14400)-60) * time.Second)
		v.mu.Unlock()
	}
	return auth.Token
}

func (v *vatChecker) hmrc(ctx context.Context, number string) (string, error) {
	token := v.hmrcToken(ctx)
	if token == "" {
		return "unavailable", errVATUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hmrcOrigin+"/organisations/vat/check-vat-number/lookup/"+number, nil)
	if err != nil {
		return "unavailable", errVATUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.hmrc.2.0+json")
	status, data := v.request(req)
	if status == 401 {
		v.mu.Lock()
		if v.token == token {
			v.token = ""
			v.expires = time.Time{}
		}
		v.mu.Unlock()
	}
	var reply struct {
		Code   string `json:"code"`
		Target struct {
			Number string `json:"vatNumber"`
		} `json:"target"`
	}
	if json.Unmarshal(data, &reply) == nil {
		if status == 200 && reply.Target.Number == number && reply.Code == "" {
			return "valid", nil
		}
		if status == 404 && reply.Code == "NOT_FOUND" {
			return "invalid", nil
		}
	}
	return "unavailable", errVATUnavailable
}
