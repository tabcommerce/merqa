// Package support exposes a private, browser-bound conversation on live storefronts.
package support

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	model "tabcommerce.io/domain/support"
	"tabcommerce.io/platform/clientip"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/storefront/internal/http/routes/cart"
	"tabcommerce.io/storefront/internal/modules/account"
	"tabcommerce.io/storefront/internal/modules/sites"
)

const path = "/api/storefront/v1/support"

type message struct {
	Seq       int64                    `json:"seq"`
	Actor     string                   `json:"actor"`
	Text      string                   `json:"text"`
	File      *model.SupportAttachment `json:"file,omitempty"`
	CreatedAt time.Time                `json:"created_at"`
}
type thread struct {
	SendPrefix string    `json:"send_prefix"`
	Messages   []message `json:"messages"`
	More       bool      `json:"more"`
}

type sessionKey struct{}

type visitorSession struct {
	store        uuid.UUID
	customer     int64
	accountToken string
}

// Bind the existing idempotency key to the thread the client read. This
// opaque concurrency check grants no authority and requires no new fields
// on storefront bridges that already forward the key.
func (v visitorSession) sendPrefix(partition string) string {
	sum := sha256.Sum256([]byte("merqa.support.send.v1\x00" + v.store.String() + "\x00" + partition + "\x00" + v.accountToken))
	return hex.EncodeToString(sum[:8])
}

func Register(router chi.Router, s *model.Service, hosts *sites.Service, secure bool, clientIPHeader string, accounts *account.Service) {
	scheme, name := "http", "merqa_support"
	if secure {
		scheme, name = "https", "__Host-merqa_support"
	}
	cookies := cart.Cookies{Secure: secure, ClientIPHeader: clientIPHeader}
	reads := &platformhttp.WindowLimiter{Limit: 120, Window: time.Minute}
	writes := &platformhttp.WindowLimiter{Limit: 20, Window: time.Minute}
	downloads := &platformhttp.WindowLimiter{Limit: 30, Window: time.Minute}
	clientKey := func(r *http.Request) string { return clientip.Resolver{}.Key(cookies.Shopper(r).IP, nil) }
	admit := func(limiter *platformhttp.WindowLimiter, next func(http.ResponseWriter, *http.Request, sites.Site)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			host := r.Host
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
			site, err := hosts.Host(r.Context(), strings.ToLower(host))
			if errors.Is(err, sites.ErrUnknownHost) || site.Redirect != "" {
				fail(w, model.ErrNotFound)
				return
			}
			if err != nil {
				fail(w, err)
				return
			}
			origin, fetch := r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site")
			if (origin != "" || r.Method != http.MethodGet) && origin != scheme+"://"+r.Host || fetch != "" && fetch != "same-origin" {
				fail(w, model.ErrForbidden)
				return
			}
			key := clientKey(r)
			if !limiter.Allow(key, time.Now()) {
				limited(w)
				return
			}
			next(w, r, site)
		}
	}
	availabilityLimit := &platformhttp.WindowLimiter{Limit: 120, Window: time.Minute}
	router.Get(path+"/availability", admit(availabilityLimit, func(w http.ResponseWriter, r *http.Request, _ sites.Site) {
		availability(w, r, s)
	}))
	protect := func(limiter *platformhttp.WindowLimiter, open bool, next func(http.ResponseWriter, *http.Request, *http.Cookie)) http.HandlerFunc {
		return admit(limiter, func(w http.ResponseWriter, r *http.Request, site sites.Site) {
			// Turning support off closes reads and new messages immediately.
			// A visitor can still request erasure with the original credential.
			if r.Method != http.MethodDelete {
				enabled, err := s.Enabled(r.Context())
				if err != nil {
					fail(w, err)
					return
				}
				if !enabled {
					fail(w, model.ErrNotFound)
					return
				}
			}
			visitor := &http.Cookie{Name: name, Path: "/", MaxAge: 90 * 24 * 60 * 60, Secure: secure, HttpOnly: true, SameSite: http.SameSiteStrictMode}
			if in := r.CookiesNamed(name); len(in) == 1 && len(in[0].Value) == 64 {
				if _, err := hex.DecodeString(in[0].Value); err == nil {
					visitor.Value = in[0].Value
				}
			}
			if visitor.Value == "" && !open {
				fail(w, model.ErrForbidden)
				return
			}
			session := visitorSession{store: site.StoreID}
			if token := cookies.AccountSession(r); token != "" {
				id, e := accounts.SupportCustomer(r.Context(), site.StoreID, token)
				if errors.Is(e, account.ErrSignedOut) {
					w.Header().Add("Set-Cookie", cookies.CustomerCookie("", 0, false, time.Now()))
					// Never silently retarget a write or erasure to the guest thread.
					if r.Method != http.MethodGet {
						platformhttp.WriteError(w, http.StatusUnauthorized, "sign_in_required", "Sign in to continue.")
						return
					}
				} else if e != nil {
					fail(w, e)
					return
				}
				if id > 0 {
					session.customer, session.accountToken = id, token
				}
			}
			r = r.WithContext(context.WithValue(r.Context(), sessionKey{}, session))
			// Keep the browser secret opaque. Never reuse a signed-in conversation
			// after logout, or when another customer signs into the same browser.
			if !open {
				visitor.Value = session.partition(visitor.Value)
			}
			next(w, r, visitor)
		})
	}
	router.Get(path, protect(reads, true, func(w http.ResponseWriter, r *http.Request, c *http.Cookie) {
		var after int64
		if raw := r.URL.Query().Get("after"); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n < 0 {
				fail(w, model.ErrInvalid)
				return
			}
			after = n
		}
		fresh := c.Value == ""
		if fresh {
			var token [32]byte
			rand.Read(token[:])
			c.Value = hex.EncodeToString(token[:])
		}
		session := r.Context().Value(sessionKey{}).(visitorSession)
		key := session.partition(c.Value)
		out, err := s.Visit(r.Context(), key, after)
		if err == nil && fresh {
			http.SetCookie(w, c)
		}
		respond(w, session.sendPrefix(key), out, err)
	}))
	router.Get(path+"/events", protect(reads, false, events(s)))
	router.Post(path, protect(writes, false, send(s, clientKey)))
	router.Delete(path, protect(writes, false, func(w http.ResponseWriter, r *http.Request, c *http.Cookie) {
		if err := s.Erase(r.Context(), c.Value); err != nil {
			fail(w, err)
			return
		}
		// Erase removed this partition. Expiring the shared browser secret
		// would strand the other accounts' and guest's retained conversations.
		w.WriteHeader(http.StatusNoContent)
	}))
	router.Get(path+"/files/{file_id}", protect(downloads, false, func(w http.ResponseWriter, r *http.Request, c *http.Cookie) {
		id, err := uuid.Parse(chi.URLParam(r, "file_id"))
		if err != nil {
			fail(w, model.ErrNotFound)
			return
		}
		file, err := s.Download(r.Context(), c.Value, id)
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Disposition", "attachment")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Header().Set("Content-Type", file.Mime)
		_, _ = w.Write(file.Data)
	}))
}

func (v visitorSession) partition(secret string) string {
	if v.customer > 0 {
		return secret + "." + strconv.FormatInt(v.customer, 10)
	}
	return secret
}
func limited(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	platformhttp.WriteError(w, 429, "rate_limited", "Please wait before retrying.")
}

func respond(w http.ResponseWriter, prefix string, out model.Thread, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	visible := thread{SendPrefix: prefix, Messages: make([]message, 0, len(out.Messages)), More: out.More}
	for _, m := range out.Messages {
		visible.Messages = append(visible.Messages, message{m.Seq, m.Actor, m.Text, m.File, m.CreatedAt})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(platformhttp.Data(visible))
}

func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, model.ErrNotFound):
		platformhttp.WriteError(w, 404, "not_found", "Support item not found.")
	case errors.Is(err, model.ErrForbidden):
		platformhttp.WriteError(w, 403, "forbidden", "Access denied.")
	case errors.Is(err, model.ErrDailyQuota):
		now := time.Now().UTC()
		next := now.Truncate(24 * time.Hour).Add(24 * time.Hour)
		w.Header().Set("Retry-After", strconv.Itoa(int((next.Sub(now)+time.Second-1)/time.Second)))
		platformhttp.WriteError(w, 429, "rate_limited", "Daily upload limit reached. You can still send a text message.")
	case errors.Is(err, model.ErrConflict):
		platformhttp.WriteError(w, 409, "conflict", "Message key already used.")
	case errors.Is(err, model.ErrInvalid):
		platformhttp.WriteError(w, 400, "invalid_request", "Invalid support request.")
	default:
		platformhttp.WriteError(w, 503, "support_unavailable", "Support is temporarily unavailable.")
	}
}
