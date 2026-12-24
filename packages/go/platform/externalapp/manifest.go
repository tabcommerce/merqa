package externalapp

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxMetadataBytes = 32 << 10
const maxJSONDepth = 16

var ErrManifest = errors.New("invalid external app metadata")
var handle = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)

type Manifest struct {
	// Resource is set by the authorizing store, never by a remote manifest.
	Resource                string   `json:"resource,omitempty"`
	ClientID                string   `json:"client_id"`
	ClientName              string   `json:"client_name"`
	ClientURI               string   `json:"client_uri,omitempty"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types,omitempty"`
	ResponseTypes           []string `json:"response_types,omitempty"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
	Scope                   string   `json:"scope"`
	Merqa                   Settings `json:"merqa"`
}

type Settings struct {
	Version      int       `json:"manifest_version"`
	Handle       string    `json:"handle,omitempty"`
	AppURL       string    `json:"app_url,omitempty"`
	WebhookHosts []string  `json:"webhook_hosts,omitempty"`
	Embed        *Embed    `json:"embed,omitempty"`
	Registry     *Registry `json:"registry,omitempty"`
}

type Document struct {
	Manifest
	Snapshot []byte
	Digest   [sha256.Size]byte
}

// readValue checks duplicate names even inside ignored objects. Decode keys
// exactly rather than matching struct fields case-insensitively.
func readValue(d *json.Decoder, depth int, keep bool) (any, error) {
	token, err := d.Token()
	if err != nil {
		return nil, ErrManifest
	}
	if _, container := token.(json.Delim); container && depth >= maxJSONDepth {
		return nil, ErrManifest
	}
	switch token {
	case json.Delim('{'):
		obj := map[string]any{}
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return nil, ErrManifest
			}
			if _, exists := obj[name]; exists {
				return nil, ErrManifest
			}
			obj[name], err = readValue(d, depth+1, keep)
			if err != nil {
				return nil, err
			}
		}
		_, err = d.Token()
		if !keep {
			return nil, err
		}
		return obj, err
	case json.Delim('['):
		var values []any
		for d.More() {
			v, err := readValue(d, depth+1, keep)
			if err != nil {
				return nil, err
			}
			if keep {
				values = append(values, v)
			}
		}
		_, err = d.Token()
		return values, err
	}
	if !keep {
		return nil, nil
	}
	return token, nil
}

func list(v any) ([]string, bool) {
	a, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, len(a))
	for i, value := range a {
		s, ok := value.(string)
		if !ok {
			return nil, false
		}
		out[i] = s
	}
	return out, true
}

// ManifestError carries only schema paths and fixed reason codes, never document values.
type ManifestError struct {
	Field, Reason string
}

func (e *ManifestError) Error() string {
	return fmt.Sprintf("%s: %s: %s", ErrManifest, e.Field, e.Reason)
}
func (e *ManifestError) Unwrap() error { return ErrManifest }

func invalid(field, reason string) error { return &ManifestError{field, reason} }

func stringField(obj map[string]any, key, path string) (string, error) {
	v, present := obj[key]
	if !present {
		return "", invalid(path, "missing")
	}
	s, ok := v.(string)
	if !ok {
		return "", invalid(path, "invalid_type")
	}
	if s == "" {
		return "", invalid(path, "missing")
	}
	return s, nil
}

func manifestObject(clientID string, raw []byte, development bool) (*url.URL, map[string]any, error) {
	u, err := ParseClientID(clientID, development)
	if err != nil {
		return nil, nil, err
	}
	if len(raw) > MaxMetadataBytes {
		return nil, nil, invalid("$", "too_long")
	}
	if !utf8.Valid(raw) {
		return nil, nil, invalid("$", "invalid_json")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	value, err := readValue(d, 0, true)
	if err != nil {
		return nil, nil, invalid("$", "invalid_json")
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, nil, invalid("$", "invalid_json")
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, nil, invalid("$", "invalid_type")
	}
	id, err := stringField(obj, "client_id", "client_id")
	if err != nil {
		return nil, nil, err
	}
	if id != clientID {
		return nil, nil, invalid("client_id", "mismatch")
	}
	return u, obj, nil
}

func ParseManifest(clientID string, raw []byte, scopes []string, development bool) (Document, error) {
	u, obj, err := manifestObject(clientID, raw, development)
	if err != nil {
		return Document{}, err
	}
	m := Manifest{ClientID: clientID}
	m.ClientName, err = stringField(obj, "client_name", "client_name")
	if err != nil {
		return Document{}, err
	}
	if utf8.RuneCountInString(m.ClientName) > 80 {
		return Document{}, invalid("client_name", "too_long")
	}
	if !validDisplayName(m.ClientName) {
		return Document{}, invalid("client_name", "invalid_format")
	}
	if err := m.parseSettings(obj, u, development); err != nil {
		return Document{}, err
	}
	if err := m.parseOAuth(obj, scopes); err != nil {
		return Document{}, err
	}
	snapshot, err := json.Marshal(m)
	if err != nil {
		return Document{}, err
	}
	if len(snapshot) > MaxMetadataBytes {
		return Document{}, invalid("$", "too_long")
	}
	return Document{m, snapshot, sha256.Sum256(raw)}, nil
}

func (m *Manifest) parseSettings(obj map[string]any, u *url.URL, development bool) error {
	raw, present := obj["merqa"]
	if !present {
		return invalid("merqa", "missing")
	}
	ext, ok := raw.(map[string]any)
	if !ok {
		return invalid("merqa", "invalid_type")
	}
	version, present := ext["manifest_version"]
	if !present {
		return invalid("merqa.manifest_version", "missing")
	}
	if _, ok := version.(json.Number); !ok {
		return invalid("merqa.manifest_version", "invalid_type")
	}
	if version != json.Number("1") {
		return invalid("merqa.manifest_version", "unsupported")
	}
	m.Merqa.Version = 1
	if _, present := ext["handle"]; present {
		var err error
		m.Merqa.Handle, err = stringField(ext, "handle", "merqa.handle")
		if err != nil {
			return err
		}
		if utf8.RuneCountInString(m.Merqa.Handle) > 32 {
			return invalid("merqa.handle", "too_long")
		}
		if !handle.MatchString(m.Merqa.Handle) {
			return invalid("merqa.handle", "invalid_format")
		}
	}
	if err := m.Merqa.parseCapabilities(ext, u, development); err != nil {
		return err
	}
	return m.parseAddresses(obj, ext, u, development)
}

func (m *Manifest) parseAddresses(obj, ext map[string]any, u *url.URL, development bool) error {
	var err error
	var ok bool
	sameHost := func(field, s string) error {
		dest, err := parseAddress(s)
		if err != nil {
			return invalid(field, "invalid_url")
		}
		if dest.Scheme != "https" {
			return invalid(field, "not_https")
		}
		if dest.Hostname() != u.Hostname() || (strings.HasPrefix(dest.Host, "[") && !strings.Contains(u.Hostname(), ":")) {
			return invalid(field, "host_mismatch")
		}
		return nil
	}
	if _, present := obj["client_uri"]; present {
		m.ClientURI, err = stringField(obj, "client_uri", "client_uri")
		if err != nil {
			return err
		}
		if err := sameHost("client_uri", m.ClientURI); err != nil {
			return err
		}
	}
	if _, present := ext["app_url"]; present {
		m.Merqa.AppURL, err = stringField(ext, "app_url", "merqa.app_url")
		if err != nil {
			return err
		}
		if err := sameHost("merqa.app_url", m.Merqa.AppURL); err != nil {
			return err
		}
	}
	if _, present := obj["redirect_uris"]; !present {
		return invalid("redirect_uris", "missing")
	}
	m.RedirectURIs, ok = list(obj["redirect_uris"])
	if !ok {
		return invalid("redirect_uris", "invalid_type")
	}
	if len(m.RedirectURIs) == 0 {
		return invalid("redirect_uris", "missing")
	}
	if len(m.RedirectURIs) > 5 {
		return invalid("redirect_uris", "too_many")
	}
	for i, s := range m.RedirectURIs {
		if err := sameHost(fmt.Sprintf("redirect_uris[%d]", i), s); err != nil {
			return err
		}
	}
	if v, present := ext["webhook_hosts"]; present {
		m.Merqa.WebhookHosts, ok = list(v)
		if !ok {
			return invalid("merqa.webhook_hosts", "invalid_type")
		}
		if len(m.Merqa.WebhookHosts) > 5 {
			return invalid("merqa.webhook_hosts", "too_many")
		}
		for i, s := range m.Merqa.WebhookHosts {
			if !dnsName(s) && !(development && u.Scheme == "http" && localWebhookHost(s)) {
				return invalid(fmt.Sprintf("merqa.webhook_hosts[%d]", i), "invalid_host")
			}
		}
	}
	return nil
}

func (m *Manifest) parseOAuth(obj map[string]any, scopes []string) error {
	var ok bool
	var err error
	if v, present := obj["grant_types"]; present {
		m.GrantTypes, ok = list(v)
		if !ok {
			return invalid("grant_types", "invalid_type")
		}
		slices.Sort(m.GrantTypes)
		if !slices.Equal(m.GrantTypes, []string{"authorization_code", "refresh_token"}) {
			return invalid("grant_types", "unsupported")
		}
	}
	if v, present := obj["response_types"]; present {
		m.ResponseTypes, ok = list(v)
		if !ok {
			return invalid("response_types", "invalid_type")
		}
		if !slices.Equal(m.ResponseTypes, []string{"code"}) {
			return invalid("response_types", "unsupported")
		}
	}
	if v, present := obj["token_endpoint_auth_method"]; present {
		if _, ok := v.(string); !ok {
			return invalid("token_endpoint_auth_method", "invalid_type")
		}
		if v != "none" {
			return invalid("token_endpoint_auth_method", "unsupported")
		}
		m.TokenEndpointAuthMethod = "none"
	}
	m.Scope, err = stringField(obj, "scope", "scope")
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, s := range strings.Split(m.Scope, " ") {
		if s == "" {
			return invalid("scope", "invalid_format")
		}
		if seen[s] {
			return invalid("scope", "duplicate")
		}
		if !slices.Contains(scopes, s) {
			return invalid("scope", "unsupported")
		}
		seen[s] = true
	}
	return nil
}

// A joining control must connect letters. A combining mark (e.g. a
// virama) may extend the preceding letter but cannot start a word.
func validDisplayName(name string) bool {
	if utf8.RuneCountInString(name) > 80 {
		return false
	}
	visible, letter, joining := false, false, false
	for _, r := range name {
		if joining && !unicode.IsLetter(r) {
			return false
		}
		joining = false
		switch {
		case r == '\u200c' || r == '\u200d':
			if !letter {
				return false
			}
			joining = true
		case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Other_Default_Ignorable_Code_Point):
			return false
		case unicode.IsMark(r):
			continue
		default:
			letter = unicode.IsLetter(r)
			visible = visible || letter || unicode.IsNumber(r) || unicode.IsSymbol(r) || unicode.IsPunct(r)
		}
	}
	return visible && !joining
}

// ParseClient accepts standard public OAuth client metadata for MCP only.
// A document that claims Merqa capabilities must pass full manifest validation.
func ParseClient(id string, raw []byte, scopes []string, development bool) (Document, error) {
	u, obj, err := manifestObject(id, raw, development)
	if err != nil {
		return Document{}, err
	}
	if _, declared := obj["merqa"]; declared {
		return ParseManifest(id, raw, scopes, development)
	}
	if _, err := stringField(obj, "client_name", "client_name"); err != nil {
		return Document{}, err
	}
	if !dnsName(u.Hostname()) {
		return Document{}, invalid("client_id", "invalid_host")
	}
	if method, present := obj["token_endpoint_auth_method"]; present && method != "none" {
		methods, ok := list(obj["token_endpoint_auth_methods_supported"])
		if !ok || !slices.Contains(methods, "none") {
			return Document{}, invalid("token_endpoint_auth_method", "unsupported")
		}
	}
	obj["token_endpoint_auth_method"] = "none"
	if g, present := obj["grant_types"]; present {
		grants, ok := list(g)
		if !ok || !slices.Contains(grants, "authorization_code") || !slices.Contains(grants, "refresh_token") {
			return Document{}, invalid("grant_types", "unsupported")
		}
		obj["grant_types"] = []string{"authorization_code", "refresh_token"}
	}
	// The published scope is a ceiling. Only the explicitly approved subset
	// is placed in the grant. No remote metadata can introduce Merqa features.
	if _, present := obj["scope"]; !present {
		obj["scope"] = strings.Join(scopes, " ")
	}
	obj["merqa"] = map[string]any{"manifest_version": 1, "webhook_hosts": []string{u.Hostname()}}
	b, err := json.Marshal(obj)
	if err != nil {
		return Document{}, err
	}
	d, err := ParseManifest(id, b, scopes, development)
	if err != nil {
		return Document{}, err
	}
	d.Resource = "mcp"
	d.Digest = sha256.Sum256(raw)
	return d, nil
}
