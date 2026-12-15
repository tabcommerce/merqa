package storefront

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Permissions struct {
	Analytics, Marketing bool
	Expires              int64
}

func consentCookie(secure bool) string {
	if secure {
		return "__Host-merqa_consent"
	}
	return "merqa_consent"
}

// ReadConsent only inspects preference cookies. Optional context is read by
// callers after the corresponding purpose has been authorized.
//
// A market that asks (required) allows nothing without a valid choice, and Global Privacy Control overrides a
// grant. A market that does not ask (legacy) allows analytics and marketing until the shopper opts out; there
// Global Privacy Control opts out of marketing unless the shopper chose on this store. An unreadable choice
// allows nothing in either (packages/contracts/storefront-consent.md).
//
// A choice lasts 180 days from the decision where the market asks. Where it does not ask, a choice (an
// opt-out above all) does not age out: it holds for as long as the browser keeps the cookie, which the
// storefront renews on every visit. Expires is the end of a dated grant and zero when there is none.
func ReadConsent(r *http.Request, store string, required, secure bool, now time.Time) Permissions {
	if required && r.Header.Get("Sec-GPC") == "1" {
		return Permissions{}
	}
	choices := r.CookiesNamed(consentCookie(secure))
	if len(choices) == 1 {
		bits, at, ok := storedChoice(choices[0].Value, store, required, now)
		if !ok {
			return Permissions{}
		}
		p := Permissions{Analytics: bits[0] == '1', Marketing: bits[1] == '1'}
		if required {
			p.Expires = at + 180*86400
		}
		return p
	}
	if required || len(choices) > 0 {
		return Permissions{}
	}
	old := r.CookiesNamed("merqa_tracking")
	if len(old) == 0 {
		return Permissions{Analytics: true, Marketing: r.Header.Get("Sec-GPC") != "1"}
	}
	if len(old) == 1 && old[0].Value == "granted" {
		return Permissions{Analytics: true, Marketing: true}
	}
	return Permissions{}
}

// storedChoice reads one consent record: its two flags and the decision time, when it is this store's and
// still counts in a market of this kind.
func storedChoice(value, store string, required bool, now time.Time) (bits string, at int64, ok bool) {
	v := strings.Split(value, ".")
	if len(v) != 4 || v[0] != "v1" || v[1] != store || len(v[2]) != 2 || strings.Trim(v[2], "01") != "" {
		return "", 0, false
	}
	at, err := strconv.ParseInt(v[3], 10, 64)
	if err != nil || at <= 0 || at > now.Add(5*time.Minute).Unix() || (required && at <= now.Add(-180*24*time.Hour).Unix()) {
		return "", 0, false
	}
	return v[2], at, true
}

// ConsentKeepSeconds is how long a choice is stored where the market does not ask: the longest browsers
// keep a cookie.
const ConsentKeepSeconds = 400 * 86400

// KeepConsent returns the cookies that store the request's readable choice again, unchanged. The browser
// records a choice itself so that it takes effect at once, but browsers cut the life of a cookie written
// by a script (Safari: seven days); the same record set by the server keeps its full period. Where the
// market asks that is what remains of the 180 days since the decision, and nothing is ever extended; where
// it does not ask it is ConsentKeepSeconds from every visit. An unreadable, foreign or duplicated record
// is left alone, and nothing is ever stored for a visitor who has not chosen.
func KeepConsent(r *http.Request, store string, required, secure bool, now time.Time) []*http.Cookie {
	name := consentCookie(secure)
	choices, old := r.CookiesNamed(name), r.CookiesNamed("merqa_tracking")
	seconds := int64(ConsentKeepSeconds)
	var out []*http.Cookie
	keep := func(name, value string) {
		out = append(out, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: int(seconds), SameSite: http.SameSiteLaxMode, Secure: secure})
	}
	switch {
	case len(choices) == 1:
		_, at, ok := storedChoice(choices[0].Value, store, required, now)
		if !ok {
			return nil
		}
		if required {
			seconds = at + 180*86400 - now.Unix()
		}
		keep(name, choices[0].Value)
	case len(choices) > 1 || required:
		return nil
	}
	// The single answer older adapters read, beside the choice or (where the market does not ask) alone.
	if len(old) == 1 && (old[0].Value == "granted" || old[0].Value == "denied") {
		keep("merqa_tracking", old[0].Value)
	}
	return out
}

func (p Permissions) Bits() string {
	bits := []byte("00")
	if p.Analytics {
		bits[0] = '1'
	}
	if p.Marketing {
		bits[1] = '1'
	}
	return string(bits)
}
