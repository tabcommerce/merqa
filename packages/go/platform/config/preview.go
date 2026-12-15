package config

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const PreviewPrefix = "/__preview/"

// Preview describes either a fixed origin or a template with one leading DNS label.
type Preview struct {
	Pattern, Host, Authority, Domain string
}

var previewName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

func ParsePreview(pattern, domain, environment string) (Preview, error) {
	invalid := fmt.Errorf("PREVIEW_ORIGIN must be a canonical preview origin or a {token} host matching PREVIEW_DOMAIN")
	wildcard := strings.Contains(pattern, "{token}")
	u, err := url.Parse(strings.Replace(pattern, "{token}", "previewtoken", 1))
	if err != nil || u.User != nil || u.Scheme != "https" && u.Scheme != "http" || u.Scheme+"://"+u.Host != strings.Replace(pattern, "{token}", "previewtoken", 1) || strings.HasSuffix(u.Host, ":") {
		return Preview{}, invalid
	}
	host := u.Hostname()
	if !previewName.MatchString(host) || len(host) > 253 {
		return Preview{}, invalid
	}
	if port := u.Port(); port != "" {
		n, e := strconv.ParseUint(port, 10, 16)
		if e != nil || n == 0 || strconv.Itoa(int(n)) != port || u.Scheme == "https" && n == 443 || u.Scheme == "http" && n == 80 {
			return Preview{}, invalid
		}
	}
	if environment == "production" && u.Scheme == "http" && host != "localhost" && !net.ParseIP(host).IsLoopback() {
		return Preview{}, invalid
	}
	p := Preview{Pattern: pattern, Host: host, Authority: u.Host}
	if wildcard {
		if !strings.HasPrefix(pattern, u.Scheme+"://{token}.") {
			return Preview{}, invalid
		}
		p.Domain = strings.TrimPrefix(host, "previewtoken.")
		if domain != "" && domain != p.Domain {
			return Preview{}, invalid
		}
	} else if domain != "" {
		return Preview{}, invalid
	}
	return p, nil
}

func PreviewURL(pattern, token string) (origin, address string) {
	if strings.Contains(pattern, "{token}") {
		origin = strings.Replace(pattern, "{token}", token, 1)
		return origin, origin + "/"
	}
	return pattern, pattern + PreviewPrefix + token + "/"
}
