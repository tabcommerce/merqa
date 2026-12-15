package pages

import (
	"net/url"
	"strings"
)

// redirectTarget is where a stored redirect sends the request (storefront-urls.md "URL redirects"):
// a local path with an optional query, or an absolute http(s) URL. The request's query parameters
// follow, after the target's own; a parameter the target already sets is not repeated.
func redirectTarget(target, path string, query url.Values) (string, bool) {
	if target == "" || target == path || strings.ContainsAny(target, "\\\r\n\t ") {
		return "", false
	}
	u, err := url.Parse(target)
	if err != nil || u.User != nil || u.Opaque != "" {
		return "", false
	}
	if strings.HasPrefix(target, "/") {
		if strings.HasPrefix(target, "//") || u.Scheme != "" || u.Host != "" || strings.Contains(target, "#") {
			return "", false
		}
	} else if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	own := u.Query()
	extra := url.Values{}
	for key, values := range query {
		if _, set := own[key]; !set {
			extra[key] = values
		}
	}
	if len(extra) > 0 {
		if u.RawQuery != "" {
			u.RawQuery += "&"
		}
		u.RawQuery += extra.Encode()
	}
	return u.String(), true
}
