package cart

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"tabcommerce.io/storefront/internal/storeapi"
)

// Cookies is the cart cookie and the shopper as the API reads them, for the
// checkout page, which reads them outside the API.
type Cookies struct {
	PreviewKey []byte
	// Secure is true behind TLS: the cookie is __Host- prefixed and Secure.
	Secure bool
	// ClientIPHeader names the header carrying the shopper's address when an
	// Edge proxies Storefront ("" uses the connection's address).
	ClientIPHeader string
}

func (c Cookies) name() string {
	if c.Secure {
		return "__Host-merqa_cart"
	}
	return "merqa_cart"
}

// Token is the cart token the browser holds, or "".
func (c Cookies) Token(r *http.Request) string {
	if cookie, err := r.Cookie(c.name()); err == nil && len(cookie.Value) <= 4096 {
		return cookie.Value
	}
	return ""
}

// Cookie is the Set-Cookie value holding token; "" clears the cookie.
func (c Cookies) Cookie(token string) string {
	age := 172800
	if token == "" {
		age = -1
	}
	return (&http.Cookie{Name: c.name(), Value: token, Path: "/", MaxAge: age, Secure: c.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode}).String()
}

func (c Cookies) customerName() string {
	if c.Secure {
		return "__Host-merqa_customer"
	}
	return "merqa_customer"
}

// AccountSession is the signed-in shopper's session, or "". The cookie holds
// it base64url-encoded.
func (c Cookies) AccountSession(r *http.Request) string {
	cookie, err := r.Cookie(c.customerName())
	if err != nil || len(cookie.Value) > 6000 {
		return ""
	}
	session, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return ""
	}
	return string(session)
}

// CustomerCookie is the Set-Cookie value holding session: until expires when
// remember is set, else for the browser session. "" clears the cookie.
func (c Cookies) CustomerCookie(session string, expires int64, remember bool, now time.Time) string {
	cookie := &http.Cookie{Name: c.customerName(), Value: base64.RawURLEncoding.EncodeToString([]byte(session)), Path: "/", Secure: c.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode}
	switch {
	case session == "":
		cookie.Value, cookie.MaxAge = "", -1
	case remember:
		cookie.MaxAge = max(int(expires-now.Unix()), 1)
	}
	return cookie.String()
}

// Shopper is who sent r: the address from the configured
// client IP header, or the connection's address.
func (c Cookies) Shopper(r *http.Request) storeapi.Shopper {
	return shopperFrom(r.Header.Get, r.RemoteAddr, c.ClientIPHeader)
}

func shopperFrom(header func(string) string, remoteAddr, clientIPHeader string) storeapi.Shopper {
	ip := ""
	if clientIPHeader != "" {
		ip = strings.TrimSpace(header(clientIPHeader))
	}
	if _, err := netip.ParseAddr(ip); err != nil {
		ip = ""
		if addr, err := netip.ParseAddrPort(remoteAddr); err == nil {
			ip = addr.Addr().Unmap().String()
		}
	}
	return storeapi.Shopper{IP: ip, UserAgent: header("User-Agent")}
}

func (c Cookies) SubscriptionCookie(token string) *http.Cookie {
	name := "merqa_subscriber"
	if c.Secure {
		name = "__Host-merqa_subscriber"
	}
	age := 30 * 24 * 60 * 60
	if token == "" {
		age = -1
	}
	return &http.Cookie{Name: name, Value: token, Path: "/", MaxAge: age, Secure: c.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode}
}
func (c Cookies) SubscriptionToken(r *http.Request) string {
	ck, err := r.Cookie(c.SubscriptionCookie("").Name)
	if err != nil || len(ck.Value) != 64 {
		return ""
	}
	return ck.Value
}

// PreviewCart authenticates a guest cart against the verified session ID.
// A live cart cookie can never be used to initialize this jar.
func (c Cookies) PreviewCart(session, token string) *http.Cookie {
	if len(c.PreviewKey) == 0 {
		return nil
	}
	mac := hmac.New(sha256.New, c.PreviewKey)
	mac.Write([]byte("preview-cart:" + session + ":" + token))
	cookie := &http.Cookie{Name: c.name() + "_preview_" + session, Path: "/", HttpOnly: true, Secure: c.Secure, SameSite: http.SameSiteLaxMode, MaxAge: 7200}
	if token == "" {
		cookie.MaxAge = -1
	}
	cookie.Value = base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) + "." + token
	return cookie
}

func (c Cookies) IsolatePreview(r *http.Request, session string) {
	expected := c.PreviewCart(session, "")
	var guest string
	if expected != nil {
		if cookie, err := r.Cookie(expected.Name); err == nil {
			if _, token, ok := strings.Cut(cookie.Value, "."); ok && len(token) <= 4096 && hmac.Equal([]byte(cookie.Value), []byte(c.PreviewCart(session, token).Value)) {
				guest = token
			}
		}
	}
	r.Header.Del("Cookie")
	r.Header.Del("Cart-Token")
	r.Header.Del("Authorization")
	if guest != "" {
		r.AddCookie(&http.Cookie{Name: c.name(), Value: guest})
	}
}

func (c Cookies) PreviewResponse(h http.Header, session string) {
	raw := h.Values("Set-Cookie")
	h.Del("Set-Cookie")
	for _, line := range raw {
		if cookie, err := http.ParseSetCookie(line); err == nil && cookie.Name == c.name() {
			if signed := c.PreviewCart(session, cookie.Value); signed != nil {
				h.Add("Set-Cookie", signed.String())
			}
		}
	}
}
