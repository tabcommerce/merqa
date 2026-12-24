package bootstrap

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"

	"tabcommerce.io/platform/config"
)

// surface is the part of the instance a request host may reach.
type surface int

const (
	// noSurface refuses the request: the host is not one of this instance's.
	noSurface surface = iota
	// storeSurface is the storefront: pages, the Storefront API, checkout and theme previews.
	storeSurface
	// shopSurface dispatches the console, APIs and storefront by path.
	shopSurface
	// feedSurface serves product feeds on FEEDS_PUBLIC_ORIGIN.
	feedSurface
	ugcSurface
)

// Only the canonical shop serves the console and its authenticated API.
// Additional storefront domains never acquire an administrative surface.
type hostPolicy struct {
	custom        func(context.Context, string) bool
	store         map[string]bool
	storeSuffixes []string
	feeds, ugc    string
	preview       config.Preview
	single        *singleOrigin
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

func hostPolicyFromEnv(environment string) (hostPolicy, error) {
	fallback := ""
	if environment == config.Development {
		fallback = "localhost,127.0.0.1,*.localhost"
	}
	stores, err := hostList("MERQA_STOREFRONT_HOSTS", fallback)
	if err != nil {
		return hostPolicy{}, err
	}
	if len(stores) == 0 {
		return hostPolicy{}, fmt.Errorf("MERQA_STOREFRONT_HOSTS is required")
	}
	p := hostPolicy{store: map[string]bool{}}
	for _, name := range stores {
		if suffix, ok := strings.CutPrefix(name, "*"); ok {
			p.storeSuffixes = append(p.storeSuffixes, suffix)
		} else {
			p.store[hostName(name)] = true
		}
	}
	origin := config.String("ADMIN_ORIGIN", config.String("PUBLIC_SCHEME", "https")+"://"+stores[0])
	canonical, err := config.ParsePreview(origin, "", environment)
	if err != nil || canonical.Domain != "" || !p.store[canonical.Host] || config.String("PREVIEW_ORIGIN", origin) != origin || os.Getenv("PREVIEW_DOMAIN") != "" {
		return hostPolicy{}, fmt.Errorf("Admin and preview must use the canonical storefront origin")
	}
	p.preview = canonical
	p.single = newSingleOrigin(origin)
	p.single.development = environment == config.Development
	if feeds, err := url.Parse(config.FeedsOrigin()); err == nil {
		p.feeds = hostName(feeds.Host)
	}
	if raw := strings.TrimSpace(os.Getenv("MERQA_UGC_HOST")); raw != "" {
		name := strings.TrimSuffix(strings.ToLower(raw), ".")
		if len(name) > 253 || !ugcDNSName.MatchString(name) || p.surface(name) != noSurface {
			return hostPolicy{}, fmt.Errorf("MERQA_UGC_HOST must be one dedicated DNS name outside the other surfaces")
		}
		p.ugc = name
	}
	return p, nil
}

func (p hostPolicy) surface(authority string) surface {
	name := hostName(authority)
	switch {
	case name == "":
		return noSurface
	case p.single != nil && strings.EqualFold(authority, p.preview.Authority):
		return shopSurface
	case name == p.preview.Host:
		return noSurface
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
