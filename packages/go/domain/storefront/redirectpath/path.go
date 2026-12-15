// Package redirectpath defines storefront redirect keys and destinations for edits and recovery.
package redirectpath

import (
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	encodedSeparator = regexp.MustCompile(`(?i)%(2f|5c|25)`)
	pagePath         = regexp.MustCompile(`^/[\pL\pN._~/\-]*$`)
	localQuery       = regexp.MustCompile(`^[\pL\pN._~%!$&'()*+,;=:@/?-]+$`)
	hostLabel        = regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
)

// The same canonical key is used for lookup, source uniqueness, and incoming edges.
func Path(raw string) (string, bool) {
	if len(raw) > 1024 || encodedSeparator.MatchString(raw) {
		return "", false
	}
	p, err := url.PathUnescape(raw)
	if err != nil || !pagePath.MatchString(p) || strings.Contains(p, "//") {
		return "", false
	}
	parts := strings.Split(strings.Trim(p, "/"), "/")
	switch strings.ToLower(parts[0]) {
	case "api", "admin", "__merqa", "wp-admin", "wp-json", "wp-login.php", "cart", "checkout", "checkouts", "account", "my-account", "password", ".well-known":
		return "", false
	}
	for _, s := range parts {
		if s == "." || s == ".." {
			return "", false
		}
	}
	if p != "/" {
		p = strings.TrimSuffix(p, "/")
	}
	return p, len(p) <= 1024
}

func Target(raw string) (value, local string, valid bool) {
	if raw == "" || len(raw) > 1024 || !utf8.ValidString(raw) || strings.ContainsRune(raw, '\\') || strings.IndexFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", "", false
	}
	if strings.HasPrefix(raw, "/") {
		path, query, hasQuery := strings.Cut(raw, "?")
		path, ok := Path(path)
		if !ok || hasQuery && !localQuery.MatchString(query) {
			return "", "", false
		}
		if hasQuery {
			value = path + "?" + query
		} else {
			value = path
		}
		return value, path, len(value) <= 1024
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") {
		return "", "", false
	}
	if port := u.Port(); port != "" {
		n, e := strconv.ParseUint(port, 10, 16)
		if e != nil || n == 0 {
			return "", "", false
		}
	}
	if strings.HasPrefix(u.Host, "[") {
		if net.ParseIP(u.Hostname()) == nil {
			return "", "", false
		}
	} else {
		for _, s := range strings.Split(u.Hostname(), ".") {
			if !hostLabel.MatchString(s) {
				return "", "", false
			}
		}
	}
	return raw, "", true
}
