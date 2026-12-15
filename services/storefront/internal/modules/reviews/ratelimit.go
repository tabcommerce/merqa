package reviews

import (
	"crypto/sha256"
	"encoding/base64"
	"net/netip"
	"time"

	platformhttp "tabcommerce.io/platform/http"
)

// SubmitLimits bound how often one review link (or signed-in session) and one client address may
// submit a review to a store within Window. Zero fields take the defaults.
type SubmitLimits struct {
	PerLink    int
	PerAddress int
	Window     time.Duration
}

func (l SubmitLimits) withDefaults() SubmitLimits {
	if l.PerLink <= 0 {
		l.PerLink = 5
	}
	if l.PerAddress <= 0 {
		l.PerAddress = 20
	}
	if l.Window <= 0 {
		l.Window = 10 * time.Minute
	}
	return l
}

type submitLimiter struct {
	links, addresses platformhttp.WindowLimiter
}

func (l *submitLimiter) allow(now time.Time, token, session, address string) bool {
	if ip, err := netip.ParseAddr(address); err == nil {
		address = ip.Unmap().String()
	}
	if address != "" && !l.addresses.Allow(address, now) {
		return false
	}
	key := session
	if token != "" {
		key = token
		// Count the sealed bytes that Verify authenticates, including equivalent encodings.
		if sealed, err := base64.RawURLEncoding.DecodeString(token); err == nil {
			key = string(sealed)
		}
	}
	if key == "" {
		return true
	}
	digest := sha256.Sum256([]byte(key))
	return l.links.Allow(string(digest[:]), now)
}
