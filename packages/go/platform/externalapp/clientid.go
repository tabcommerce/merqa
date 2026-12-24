// Package externalapp validates external app metadata and signed extensions.
package externalapp

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var ErrClientID = errors.New("invalid external app client_id")
var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func dnsName(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for _, part := range strings.Split(host, ".") {
		if !label.MatchString(part) {
			return false
		}
	}
	// Exclude numeric and hexadecimal IPv4 spellings recognized by browsers.
	last := host[strings.LastIndexByte(host, '.')+1:]
	if strings.Trim(last, "0123456789") == "" {
		return false
	}
	if strings.HasPrefix(last, "0x") && strings.Trim(last[2:], "0123456789abcdef") == "" {
		return false
	}
	return true
}

func parseAddress(raw string) (*url.URL, error) {
	if strings.ContainsAny(raw, "#\\") || strings.IndexFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return nil, ErrClientID
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") || !strings.HasPrefix(raw, u.Scheme+"://") {
		return nil, ErrClientID
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return nil, ErrClientID
		}
	}
	return u, nil
}

// ParseClientID preserves the original spelling. Only literal loopback and
// localhost are eligible for development HTTP. No DNS result grants this exception.
func ParseClientID(raw string, development bool) (*url.URL, error) {
	return parseAppURL(raw, development, true)
}

func parseAppURL(raw string, development, requirePath bool) (*url.URL, error) {
	if len(raw) > 2048 || strings.Contains(raw, "?") {
		return nil, ErrClientID
	}
	u, err := parseAddress(raw)
	if err != nil || requirePath && (u.Path == "" || u.Path == "/") || strings.Contains(u.Path, "\\") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return nil, ErrClientID
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "." || segment == ".." {
			return nil, ErrClientID
		}
	}
	host := u.Hostname()
	ip, _ := netip.ParseAddr(host)
	if development && u.Scheme == "http" && (u.Host == "localhost" || strings.HasPrefix(u.Host, "localhost:") || ip.IsLoopback() && ip.Zone() == "") {
		return u, nil
	}
	if u.Scheme != "https" || !dnsName(host) || (u.Host != host && u.Host != host+":443") {
		return nil, ErrClientID
	}
	return u, nil
}
