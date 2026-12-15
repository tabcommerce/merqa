// Package identity puts the verified user and store on the request context.
// Every store-scoped handler reads the store from here, never from request
// parameters (docs/ai/coding-rules.md).
package identity

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"golang.org/x/text/language"

	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/audit"
	platformhttp "tabcommerce.io/platform/http"
)

const (
	// CookieName is the session cookie in development, which runs on plain http.
	CookieName = "merqa_session"
	// SecureCookieName is the session cookie everywhere else. Browsers accept a __Host- cookie only
	// host-only, at Path=/ and Secure, so a store on a sibling subdomain cannot set one for the Admin.
	SecureCookieName = "__Host-merqa_session"
	StoreHeader      = "X-Merqa-Store"
)

// SessionCookieName is the session cookie's name in the given mode (svc.Config.SecureCookies).
func SessionCookieName(secure bool) string {
	if secure {
		return SecureCookieName
	}
	return CookieName
}

// CarriesSession reports whether the request holds a session cookie of either mode.
func CarriesSession(r *http.Request) bool {
	for _, name := range []string{CookieName, SecureCookieName} {
		if _, err := r.Cookie(name); err == nil {
			return true
		}
	}
	return false
}

// maxSessionCookies bounds the same-named session cookies checked per request.
const maxSessionCookies = 2

// Resolver checks a session token and the user's membership in a store.
type Resolver func(ctx context.Context, token string, storeID uuid.UUID) (accounts.Access, error)

type key struct{}

type requestIdentity struct {
	acceptLanguage string
	token          string
	access         accounts.Access
}

// fromAdmin reports whether the browser sent the request from the Admin's own origin, or as a
// top-level navigation to it (a provider's return, a link). A storefront on a sibling host or
// another port is the same site, so its scripts' requests carry the SameSite session cookie too;
// they stay anonymous. Requests without fetch metadata do not come from a page's script.
func fromAdmin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return true
	}
	return r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document"
}

// Middleware resolves the session cookie and instance membership. Requests
// without a valid session pass through unauthenticated; handlers decide.
// Only the cookie of the given mode counts: in secure mode a plain merqa_session,
// which a sibling subdomain could set, is never read. The cookie counts only on
// requests from the Admin's own origin (fromAdmin).
func Middleware(resolve Resolver, secure bool) func(http.Handler) http.Handler {
	name := SessionCookieName(secure)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !fromAdmin(r) {
				next.ServeHTTP(w, r)
				return
			}
			id := requestIdentity{}
			// A cookie left at the old Path=/api is sent before the Path=/ one; try the first few.
			tried := 0
			for _, cookie := range r.CookiesNamed(name) {
				if cookie.Value == "" || tried == maxSessionCookies {
					continue
				}
				tried++
				access, err := resolve(r.Context(), cookie.Value, uuid.Nil)
				if errors.Is(err, accounts.ErrNoSession) {
					continue
				}
				if err != nil {
					platformhttp.WriteError(w, http.StatusServiceUnavailable, "session_unavailable", "could not check the session")
					return
				}
				if access.Role == "support" {
					w.Header().Set("Cache-Control", "private, no-store")
					route := chi.RouteContext(r.Context())
					if route == nil || !supportAllowed(access.SupportScope, r.Method, route) {
						platformhttp.WriteError(w, http.StatusForbidden, "support_forbidden", "This action is outside the support grant")
						return
					}
				}
				id.acceptLanguage = r.Header.Get("Accept-Language")
				id.token, id.access = cookie.Value, access
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), key{}, id)))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// WithStore marks ctx as acting in storeID (tests and command-line tools).
func WithStore(ctx context.Context, userID, storeID uuid.UUID) context.Context {
	return context.WithValue(ctx, key{}, requestIdentity{access: accounts.Access{UserID: userID, StoreID: storeID, Role: "owner"}})
}

// WithAccess marks ctx as acting with access in its store (tests).
func WithAccess(ctx context.Context, access accounts.Access) context.Context {
	return context.WithValue(ctx, key{}, requestIdentity{access: access})
}

// Permit refuses with 403 unless the request's store access holds permission
// (owners hold every one), for checks that depend on the request body.
func Permit(ctx context.Context, permission string) error {
	access, err := Access(ctx)
	if err != nil {
		return err
	}
	if !access.Can(permission) {
		return platformhttp.NewHumaError(http.StatusForbidden, "permission_required", "This role cannot perform this action")
	}
	return nil
}

func get(ctx context.Context) (requestIdentity, bool) {
	id, ok := ctx.Value(key{}).(requestIdentity)
	return id, ok && (id.access.UserID != uuid.Nil || id.access.Role == "support")
}

var errUnauthenticated = platformhttp.NewHumaError(http.StatusUnauthorized, "unauthenticated", "sign in first")

// User returns the signed-in user, or a 401 Huma error.
func User(ctx context.Context) (uuid.UUID, error) {
	if id, ok := get(ctx); ok && id.access.UserID != uuid.Nil {
		return id.access.UserID, nil
	}
	return uuid.Nil, errUnauthenticated
}

// AdminLocale follows the member preference, then the browser matching rules in packages/web/i18n.
func AdminLocale(ctx context.Context) string {
	id, _ := get(ctx)
	if id.access.Locale != "" {
		return id.access.Locale
	}
	tags, _, _ := language.ParseAcceptLanguage(id.acceptLanguage)
	for _, tag := range tags {
		base, _, _ := tag.Raw()
		code := base.String()
		if code == "zh" {
			return "zh-CN"
		}
		if slices.Contains(accounts.Locales, code) {
			return code
		}
	}
	return "en"
}

// Session returns the request's session token, for signing out.
func Session(ctx context.Context) (string, bool) {
	id, ok := get(ctx)
	return id.token, ok && id.token != ""
}

// Store returns the instance identity for a signed-in member.
func Store(ctx context.Context) (uuid.UUID, error) {
	id, ok := get(ctx)
	switch {
	case !ok:
		return uuid.Nil, errUnauthenticated
	case id.access.StoreID == uuid.Nil:
		return uuid.Nil, platformhttp.NewHumaError(http.StatusForbidden, "store_forbidden", "you do not have access to this store")
	}
	return id.access.StoreID, nil
}

// Actor is the signed-in user acting in the request's store, for audited writes.
func Actor(ctx context.Context) (audit.Actor, error) {
	storeID, err := Store(ctx)
	if err != nil {
		return audit.Actor{}, err
	}
	if a, ok := Support(ctx); ok {
		return audit.Actor{StoreID: storeID, SupportName: a.SupportName}, nil
	}
	userID, err := User(ctx)
	return audit.Actor{StoreID: storeID, UserID: userID}, err
}

// SessionCookie sets (or, with an empty token, clears) the session cookie.
func SessionCookie(token string, expires time.Time, secure bool) http.Cookie {
	c := http.Cookie{
		Name: SessionCookieName(secure), Value: token, Path: "/", Expires: expires,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode,
	}
	if token == "" {
		c.MaxAge = -1
	}
	return c
}

// Access returns the verified store-scoped role and capabilities supplied by identity resolution.
func Access(ctx context.Context) (accounts.Access, error) {
	if _, err := Store(ctx); err != nil {
		return accounts.Access{}, err
	}
	id, _ := get(ctx)
	return id.access, nil
}

// Support reports the non-account principal on an admitted Admin request.
func Support(ctx context.Context) (accounts.Access, bool) {
	id, ok := get(ctx)
	return id.access, ok && id.access.Role == "support"
}
