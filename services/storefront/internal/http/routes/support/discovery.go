package support

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"tabcommerce.io/storefront/internal/modules/sites"
)

// Discovery is a public pointer, never a proxy for the Admin authority.
// Only a configured issuer may be advertised, even for a custom shop domain.
func Discovery(router chi.Router, hosts *sites.Service, origin string) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return
	}
	issuer := "https://" + u.Host
	router.Get("/.well-known/merqa", func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, e := net.SplitHostPort(host); e == nil {
			host = name
		}
		site, e := hosts.Host(r.Context(), strings.ToLower(host))
		if e != nil || site.Redirect != "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "owner_mcp": issuer + "/mcp", "authorization_server_metadata": issuer + "/.well-known/oauth-authorization-server"})
	})
}
