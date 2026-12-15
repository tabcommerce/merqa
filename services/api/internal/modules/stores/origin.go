package stores

import (
	"crypto/rand"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Origin is the storefront origin pattern, e.g. http://{handle}.localhost:8081
// in development or https://{handle}.<platform domain> in production. Every
// store gets the platform host <handle>.<suffix> (PRD FR-01 phase one).
type Origin struct {
	scheme, suffix, port string
	// reserved are labels the operator's own hosts occupy under suffix.
	reserved []string
}

func ParseOrigin(pattern string) (Origin, error) {
	u, err := url.Parse(strings.Replace(pattern, "{handle}", "x", 1))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.HasPrefix(u.Hostname(), "x.") ||
		!strings.Contains(pattern, "{handle}.") || u.Path != "" {
		return Origin{}, fmt.Errorf("storefront origin %q: want scheme://{handle}.<domain>[:port]", pattern)
	}
	return Origin{scheme: u.Scheme, suffix: strings.TrimPrefix(u.Hostname(), "x."), port: u.Port()}, nil
}

// URL is the storefront address for a platform host.
func (o Origin) URL(host string) string {
	if o.port != "" {
		host += ":" + o.port
	}
	return o.scheme + "://" + host
}

// StorefrontURL is the address shoppers use for the store's primary domain (custom-domains.md
// "Primary domain"): the platform origin's scheme and port for its platform domain, https for a
// custom domain; "" without one.
func (o Origin) StorefrontURL(host string, platform bool) string {
	switch {
	case host == "":
		return ""
	case platform:
		return o.URL(host)
	default:
		return "https://" + host
	}
}

// Handles that would collide with platform hosts or pass for the platform.
var reservedHandles = []string{
	"account", "accounts", "admin", "api", "app", "apps", "assets", "auth", "billing", "blog", "cdn", "checkout",
	"console", "dashboard", "dev", "docs", "edge", "help", "login", "mail", "ops", "origin", "pay", "payments",
	"preview", "register", "signin", "signup", "sso", "staging", "static", "status", "support", "www",
}

// Reserve also keeps, for each of the operator's hosts or URLs (OPS_HOST, the
// assets and preview origins), the label it occupies directly under the
// platform suffix. Hosts elsewhere reserve nothing.
func (o Origin) Reserve(hosts ...string) Origin {
	o.reserved = slices.Clone(o.reserved)
	for _, raw := range hosts {
		host := raw
		if strings.Contains(raw, "://") {
			u, err := url.Parse(strings.NewReplacer("{token}", "x", "{handle}", "x").Replace(raw))
			if err != nil {
				continue
			}
			host = u.Hostname()
		}
		rest, ok := strings.CutSuffix(strings.ToLower(host), "."+o.suffix)
		if !ok || rest == "" {
			continue
		}
		o.reserved = append(o.reserved, rest[strings.LastIndex(rest, ".")+1:])
	}
	return o
}

// candidateHosts are the hosts a new store may take, best first: the name's
// handle, then the handle with random suffixes.
func (o Origin) candidateHosts(name string) ([]string, error) {
	handle := Handle(name)
	var out []string
	if !slices.Contains(reservedHandles, handle) && !slices.Contains(o.reserved, handle) {
		out = append(out, handle+"."+o.suffix)
	}
	for range 4 {
		suffix, err := randomSuffix()
		if err != nil {
			return nil, err
		}
		out = append(out, handle+"-"+suffix+"."+o.suffix)
	}
	return out, nil
}

// Handle turns a store name into a DNS label: lowercase ASCII letters and
// digits joined by single hyphens, at most 30 characters.
func Handle(name string) string {
	var b strings.Builder
	hyphen := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			if hyphen && b.Len() > 0 {
				b.WriteByte('-')
			}
			hyphen = false
			b.WriteRune(r)
		default:
			hyphen = true
		}
	}
	handle := strings.Trim(b.String(), "-")
	if len(handle) > 30 {
		handle = strings.Trim(handle[:30], "-")
	}
	if handle == "" {
		return "store"
	}
	return handle
}

func randomSuffix() (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	raw := make([]byte, 4)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	for i, b := range raw {
		raw[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(raw), nil
}

func firstFree(candidates, taken []string) string {
	for _, c := range candidates {
		if !slices.Contains(taken, c) {
			return c
		}
	}
	return ""
}
