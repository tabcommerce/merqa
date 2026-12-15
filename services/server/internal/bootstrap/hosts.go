package bootstrap

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"

	apiRuntime "tabcommerce.io/api/serverruntime"
	"tabcommerce.io/platform/config"
	platformhttp "tabcommerce.io/platform/http"
)

// surface is the part of the instance a request host may reach.
type surface int

const (
	// noSurface refuses the request: the host is not one of this instance's.
	noSurface surface = iota
	// storeSurface is the storefront: pages, the Storefront API, checkout and theme previews.
	storeSurface
	// adminSurface is the Admin and every API of services/api.
	adminSurface
	// feedSurface serves product feeds on FEEDS_PUBLIC_ORIGIN.
	feedSurface
	ugcSurface
	previewSurface
)

// hostPolicy names the hosts of each surface. Merchant theme code and injected scripts run on the
// storefront's origin, so the Admin never shares it: a host reaches one surface or none.
type hostPolicy struct {
	custom       func(context.Context, string) bool
	admin, store map[string]bool
	// storeSuffixes are the "*.name" storefront entries and the preview domain, each as ".name":
	// they match one more label.
	storeSuffixes []string
	feeds         string
	ugc           string
	// adminListen is the Admin's own listener for instances with one hostname; empty serves the
	// Admin on the main listener, by host.
	adminListen   string
	preview       config.Preview
	previewListen string
}

var ugcDNSName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// hostName is the lower-case host of an authority, without its port or trailing dot.
func hostName(authority string) string {
	return strings.ToLower(strings.TrimSuffix((&url.URL{Host: authority}).Hostname(), "."))
}

func hostList(key, fallback string) ([]string, error) {
	var names []string
	for entry := range strings.SplitSeq(config.String(key, fallback), ",") {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(entry, "*."), ".")
		if strings.ContainsAny(name, "/@?#*\\ \t") || name == "" || hostName(name) != strings.Trim(name, "[]") {
			return nil, fmt.Errorf("%s: %q is not a host name (no scheme, port or path)", key, entry)
		}
		names = append(names, strings.TrimSuffix(entry, "."))
	}
	return names, nil
}

// hostPolicyFromEnv reads MERQA_STOREFRONT_HOSTS, MERQA_ADMIN_HOSTS and MERQA_ADMIN_LISTEN_ADDR.
// Only development has defaults: the storefront on localhost and <store>.localhost, the Admin on
// admin.localhost.
func hostPolicyFromEnv(environment string) (hostPolicy, error) {
	storeDefault, adminDefault := "", ""
	if environment == config.Development {
		storeDefault, adminDefault = "localhost,127.0.0.1,*.localhost", "admin.localhost"
	}
	stores, err := hostList("MERQA_STOREFRONT_HOSTS", storeDefault)
	if err != nil {
		return hostPolicy{}, err
	}
	admins, err := hostList("MERQA_ADMIN_HOSTS", adminDefault)
	if err != nil {
		return hostPolicy{}, err
	}
	if len(stores) == 0 || len(admins) == 0 {
		return hostPolicy{}, fmt.Errorf("MERQA_STOREFRONT_HOSTS and MERQA_ADMIN_HOSTS are required: the storefront and the Admin answer on separate hosts")
	}
	p := hostPolicy{admin: map[string]bool{}, store: map[string]bool{}, adminListen: os.Getenv("MERQA_ADMIN_LISTEN_ADDR")}
	for _, name := range stores {
		if suffix, ok := strings.CutPrefix(name, "*"); ok {
			p.storeSuffixes = append(p.storeSuffixes, suffix)
		} else {
			p.store[hostName(name)] = true
		}
	}
	if preview := hostName(os.Getenv("PREVIEW_DOMAIN")); preview != "" {
		p.storeSuffixes = append(p.storeSuffixes, "."+preview)
	}
	if feeds, err := url.Parse(config.FeedsOrigin()); err == nil {
		p.feeds = hostName(feeds.Host)
	}
	for _, name := range admins {
		if strings.HasPrefix(name, "*") {
			return hostPolicy{}, fmt.Errorf("MERQA_ADMIN_HOSTS: %q must be an exact host name", name)
		}
		name = hostName(name)
		// One listener tells the surfaces apart by host alone.
		if p.adminListen == "" && (p.store[name] || name == p.feeds) {
			return hostPolicy{}, fmt.Errorf("%q cannot be both an Admin host and a public one: give the Admin its own host name, or its own port with MERQA_ADMIN_LISTEN_ADDR", name)
		}
		p.admin[name] = true
	}
	p.previewListen = config.String("MERQA_PREVIEW_LISTEN_ADDR", "")
	if pattern := config.String("PREVIEW_ORIGIN", ""); pattern != "" {
		preview, err := config.ParsePreview(pattern, config.String("PREVIEW_DOMAIN", ""), environment)
		if err != nil {
			return hostPolicy{}, err
		}
		if preview.Domain != "" {
			if p.previewListen != "" || config.String("PREVIEW_DOMAIN", "") == "" {
				return hostPolicy{}, fmt.Errorf("preview template requires PREVIEW_DOMAIN and no dedicated listener")
			}
			for name := range p.store {
				if strings.HasSuffix(name, "."+preview.Domain) {
					return hostPolicy{}, fmt.Errorf("store host overlaps preview domain")
				}
			}
			if strings.HasSuffix(p.feeds, "."+preview.Domain) {
				return hostPolicy{}, fmt.Errorf("feeds host overlaps preview domain")
			}
			for name := range p.admin {
				if strings.HasSuffix(name, "."+preview.Domain) {
					return hostPolicy{}, fmt.Errorf("Admin host overlaps preview domain")
				}
			}
		} else {
			name := preview.Host
			shopOrigin := strings.Replace(config.String("STOREFRONT_ORIGIN", ""), "{handle}.", "", 1)
			if strings.EqualFold(shopOrigin, pattern) || strings.EqualFold(strings.TrimSuffix(config.String("ADMIN_ORIGIN", ""), "/"), pattern) || strings.EqualFold(config.FeedsOrigin(), pattern) ||
				(p.previewListen == "" && (p.surface(name, false) != noSurface || p.admin[name])) ||
				(p.previewListen != "" && (!p.store[name] || preview.Authority == name)) {
				return hostPolicy{}, fmt.Errorf("PREVIEW_ORIGIN must use a separate hostname or a dedicated shop port")
			}
			p.preview = preview
		}
	}
	if raw := strings.TrimSpace(os.Getenv("MERQA_UGC_HOST")); raw != "" {
		name := strings.TrimSuffix(strings.ToLower(raw), ".")
		if len(name) > 253 || !ugcDNSName.MatchString(name) || p.admin[name] || p.surface(name, false) != noSurface {
			return hostPolicy{}, fmt.Errorf("MERQA_UGC_HOST must be one dedicated DNS name outside the other surfaces")
		}
		p.ugc = name
	}
	return p, nil
}

// surface is what the request's Host reaches on the main listener, or on the Admin's own.
func (p hostPolicy) surface(authority string, adminListener bool) surface {
	name := hostName(authority)
	switch {
	case name == "":
		return noSurface
	case adminListener || p.adminListen == "" && p.admin[name]:
		// An exact Admin host wins over a storefront wildcard.
		if p.admin[name] {
			return adminSurface
		}
		return noSurface
	case p.previewListen == "" && name == p.preview.Host:
		return previewSurface
	case name == p.ugc:
		return ugcSurface
	case p.store[name]:
		return storeSurface
	case name == p.feeds:
		return feedSurface
	}
	for _, suffix := range p.storeSuffixes {
		if label, ok := strings.CutSuffix(name, suffix); ok && label != "" && !strings.Contains(label, ".") {
			return storeSurface
		}
	}
	return noSurface
}

// A legacy browser can send an Admin cookie across ports without fetch metadata.
func guardFallbackWrites(hosts hostPolicy, next http.Handler, adminOrigin string) http.Handler {
	names := apiRuntime.AdminCookieNames()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "" && hosts.surface(r.Host, false) == storeSurface &&
			!(r.Method == http.MethodPost && r.URL.Path == hostSignInPath) {
			for _, name := range names {
				if _, err := r.Cookie(name); err == nil && !legacyAdminOrigin(r, adminOrigin) {
					platformhttp.WriteError(w, http.StatusForbidden, "cross_origin_request", "cross-origin request refused")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func legacyAdminOrigin(r *http.Request, adminOrigin string) bool {
	expected, err := url.Parse(adminOrigin)
	if err != nil || expected.Host == "" || !strings.EqualFold(expected.Host, r.Host) {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		return origin == adminOrigin
	}
	ref, err := url.Parse(r.Referer())
	return err == nil && ref.Host != "" && ref.Scheme+"://"+ref.Host == adminOrigin
}
