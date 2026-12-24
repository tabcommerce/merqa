package externalapp

import (
	"crypto/ed25519"
	"encoding/json"
	"net/url"
	"slices"
)

type Embed struct {
	URL      string `json:"url"`
	Protocol int    `json:"protocol"`
}

type Registry struct {
	URL       string `json:"url"`
	PublicKey string `json:"public_key"`
}

func (s Settings) Clone() Settings {
	s.WebhookHosts = slices.Clone(s.WebhookHosts)
	if s.Embed != nil {
		e := *s.Embed
		s.Embed = &e
	}
	if s.Registry != nil {
		r := *s.Registry
		s.Registry = &r
	}
	return s
}

// Capabilities reads a previously approved snapshot without consulting the
// live manifest or reinterpreting existing grants against today's scopes.
func Capabilities(clientID string, snapshot []byte, development bool) (Settings, error) {
	u, obj, err := manifestObject(clientID, snapshot, development)
	if err != nil {
		return Settings{}, err
	}
	var m Manifest
	if err := m.parseSettings(obj, u, development); err != nil {
		return Settings{}, err
	}
	return m.Merqa, nil
}

func (s *Settings) parseCapabilities(ext map[string]any, client *url.URL, development bool) error {
	if raw, present := ext["embed"]; present {
		obj, ok := raw.(map[string]any)
		if !ok {
			return invalid("merqa.embed", "invalid_type")
		}
		address, err := stringField(obj, "url", "merqa.embed.url")
		if err != nil {
			return err
		}
		u, err := parseAppURL(address, development, false)
		if err != nil {
			return invalid("merqa.embed.url", "invalid_url")
		}
		if u.Scheme != client.Scheme || u.Hostname() != client.Hostname() || effectivePort(u) != effectivePort(client) {
			return invalid("merqa.embed.url", "host_mismatch")
		}
		if obj["protocol"] != json.Number("1") {
			return invalid("merqa.embed.protocol", "unsupported")
		}
		if len(obj) != 2 {
			return invalid("merqa.embed", "unsupported")
		}
		s.Embed = &Embed{URL: address, Protocol: 1}
	}
	if raw, present := ext["registry"]; present {
		obj, ok := raw.(map[string]any)
		if !ok {
			return invalid("merqa.registry", "invalid_type")
		}
		address, err := stringField(obj, "url", "merqa.registry.url")
		if err != nil {
			return err
		}
		key, err := stringField(obj, "public_key", "merqa.registry.public_key")
		if err != nil {
			return err
		}
		if len(obj) != 2 {
			return invalid("merqa.registry", "unsupported")
		}
		r := Registry{URL: address, PublicKey: key}
		if _, err := r.validate(development); err != nil {
			return err
		}
		s.Registry = &r
	}
	return nil
}

func effectivePort(u *url.URL) string {
	if u.Port() != "" {
		return u.Port()
	}
	if u.Scheme == "http" {
		return "80"
	}
	return "443"
}

func (r Registry) validate(development bool) (*url.URL, error) {
	u, err := parseAppURL(r.URL, development, false)
	if err != nil {
		return nil, invalid("merqa.registry.url", "invalid_url")
	}
	if len(decodeURL(r.PublicKey)) != ed25519.PublicKeySize {
		return nil, invalid("merqa.registry.public_key", "invalid_format")
	}
	return u, nil
}
