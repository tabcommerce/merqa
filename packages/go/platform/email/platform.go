package email

import (
	"encoding/json"
	"net/mail"
	"strings"
)

// PlatformSettingKey is the ops_settings row holding the platform's own email
// account (ops-console.md "Platform email"): account codes, owner billing email.
const PlatformSettingKey = "email"

// PlatformSetting is that row's value; the Resend API key is its sealed secret.
type PlatformSetting struct {
	From    string `json:"from"`
	KeyHint string `json:"key_hint"`
}

// ValidPlatform reports a usable platform Resend account: an "re_" key and a
// From address.
func ValidPlatform(key, from string) bool {
	if !strings.HasPrefix(key, "re_") || strings.ContainsAny(key+from, "\r\n") {
		return false
	}
	a, err := mail.ParseAddress(from)
	return err == nil && a.Address != ""
}

// Platform resolves the platform email account: the console row when it opens
// and validates, else the server environment's key and From, else none (ok
// false). open unseals the row's secret.
func Platform(value, sealed []byte, open func([]byte) ([]byte, error), envKey, envFrom string) (cfg Config, source string, ok bool) {
	if len(value) > 0 && sealed != nil {
		var s PlatformSetting
		if json.Unmarshal(value, &s) == nil {
			if key, err := open(sealed); err == nil && ValidPlatform(string(key), s.From) {
				return Config{Provider: "resend", From: s.From, APIKey: string(key)}, "console", true
			}
		}
	}
	if ValidPlatform(envKey, envFrom) {
		return Config{Provider: "resend", From: envFrom, APIKey: envKey}, "environment", true
	}
	return Config{}, "none", false
}
