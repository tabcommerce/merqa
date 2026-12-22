package account

import (
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	platformhttp "tabcommerce.io/platform/http"
)

// Merqa Host sign-in (packages/contracts/host-sso.md).
const (
	// HostSignInPath is where the Host console's form posts the ticket, on the Admin host.
	HostSignInPath = "/auth/host"
	// HostSignInFailed is where every refused ticket lands: the ordinary sign-in page with one
	// notice that does not say why.
	HostSignInFailed = "/admin/sign-in?host=failed"
	// HostSignInsPerClient tickets may be presented from one client address per
	// HostSignInWindow, per process, before any of them reaches the database.
	HostSignInsPerClient = 20
	HostSignInWindow     = 10 * time.Minute
	// hostSignInBody bounds the form: one ticket of at most accounts.HostTicketMaxBytes.
	hostSignInBody = 4096
)

// HostSignIn answers POST /auth/host: the signed form ticket starts a merchant or support
// session and sends the browser to the Admin's home.
// Without a control plane key the route does not exist (404). The ticket is the credential, so
// the route takes the cross-site post the Host console makes and reads no cookie.
func (h *Handler) HostSignIn(logger *slog.Logger) http.Handler {
	limit := &platformhttp.WindowLimiter{Limit: HostSignInsPerClient, Window: HostSignInWindow, MaxKeys: 4096}
	leave := func(w http.ResponseWriter, r *http.Request, to string) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, to, http.StatusSeeOther)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.accounts.HostSignInConfigured() {
			platformhttp.WriteError(w, http.StatusNotFound, "not_found", "not found")
			return
		}
		if !limit.Allow(h.clientIP.RequestKey(r), time.Now()) {
			w.Header().Set("Retry-After", "60")
			leave(w, r, HostSignInFailed)
			return
		}
		token := ""
		if kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && kind == "application/x-www-form-urlencoded" {
			r.Body = http.MaxBytesReader(w, r.Body, hostSignInBody)
			// PostFormValue reads the body only: a ticket in the URL would reach logs and Referer.
			token = r.PostFormValue("token")
		}
		session, err := h.accounts.EnterFromHost(r.Context(), token)
		switch {
		case errors.Is(err, accounts.ErrHostSSODisabled):
			platformhttp.WriteError(w, http.StatusNotFound, "not_found", "not found")
			return
		case err != nil:
			if !errors.Is(err, accounts.ErrHostTicket) {
				logger.Error("host sign-in failed", "error", err)
			}
			leave(w, r, HostSignInFailed)
			return
		}
		cookie := identity.SessionCookie(session.Token, session.ExpiresAt, h.secureCookies)
		http.SetCookie(w, &cookie)
		leave(w, r, "/admin")
	})
}
