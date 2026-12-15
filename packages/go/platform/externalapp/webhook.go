package externalapp

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Only two literal authorities, optionally with a canonical numeric port.
// In particular, localhost and 127.0.0.1 are not interchangeable.
func localWebhookHost(host string) bool {
	name, port, explicit := strings.Cut(host, ":")
	if name != "localhost" && name != "127.0.0.1" {
		return false
	}
	if !explicit {
		return true
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0 && strconv.FormatUint(n, 10) == port
}

// DevelopmentWebhook permits local HTTP only for client IDs that are themselves
// development-only. Never resolve a name to decide eligibility.
func DevelopmentWebhook(clientID, raw string, development bool) bool {
	if !development || len(raw) > 2048 {
		return false
	}
	client, err := ParseClientID(clientID, development)
	if err != nil || client.Scheme != "http" {
		return false
	}
	dest, err := parseAddress(raw)
	return err == nil && dest.Scheme == "http" && localWebhookHost(dest.Host)
}

// AcceptsWebhook checks a destination against an installed snapshot. Public
// destinations still pass the ordinary HTTPS and resolved-address checks.
func (m Manifest) AcceptsWebhook(raw string, development bool) bool {
	u, err := url.Parse(raw)
	if err != nil || !slices.Contains(m.Merqa.WebhookHosts, u.Host) {
		return false
	}
	if u.Scheme == "https" {
		return dnsName(u.Host)
	}
	return DevelopmentWebhook(m.ClientID, raw, development)
}
