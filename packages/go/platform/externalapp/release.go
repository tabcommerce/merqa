package externalapp

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxReleaseBytes        = 4 << 20
	MaxReleasePayloadBytes = 2 << 20
	MaxReleaseFileBytes    = 256 << 10
	MaxReleaseFiles        = 128
)

var (
	ErrRelease      = errors.New("invalid app extension release")
	releaseVersion  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	scriptDirectory = regexp.MustCompile(`^(/[A-Za-z0-9._~+-]+)+/?$`)
	releaseFilename = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,119}$`)
)

// ScriptDirectory is stricter than the signed asset URL. Serialize only
// unambiguous CSP path segments, never a whole host or encoded delimiters.
func ScriptDirectory(raw string, development bool) (string, bool) {
	u, err := parseAppURL(raw, development, true)
	if err != nil || !scriptDirectory.MatchString(u.EscapedPath()) || strings.Contains(raw, "%") || strings.Contains(u.Host, "[") {
		return "", false
	}
	return strings.TrimSuffix(raw, "/") + "/", true
}

type Release struct {
	ClientID string            `json:"client_id"`
	Sequence int64             `json:"sequence"`
	Version  string            `json:"version"`
	AssetURL string            `json:"asset_url"`
	Files    map[string]string `json:"files"`
}

// Validate checks release contents. Call VerifyRelease for untrusted signed packages.
func (r Release) Validate(development bool) error {
	if _, err := ParseClientID(r.ClientID, development); err != nil {
		return ErrRelease
	}
	if _, err := parseAppURL(r.AssetURL, development, false); err != nil {
		return ErrRelease
	}
	if r.Sequence <= 0 || !releaseVersion.MatchString(r.Version) || len(r.Files) > MaxReleaseFiles {
		return ErrRelease
	}
	var entry bool
	var total int
	for path, content := range r.Files {
		dir, name, _ := strings.Cut(path, "/")
		if !releaseFilename.MatchString(name) || strings.Contains(name, "..") || len(content) > MaxReleaseFileBytes || !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
			return ErrRelease
		}
		total += len(content)
		if total > MaxReleasePayloadBytes {
			return ErrRelease
		}
		switch dir {
		case "blocks", "snippets":
			if !strings.HasSuffix(name, ".liquid") {
				return ErrRelease
			}
			entry = entry || dir == "blocks"
		case "locales", "schema":
			if !strings.HasSuffix(name, ".json") || !json.Valid([]byte(content)) {
				return ErrRelease
			}
		case "checkout":
			if !strings.HasSuffix(name, ".txt") || !ValidCheckoutText(content) {
				return ErrRelease
			}
			entry = true
		default:
			return ErrRelease
		}
	}
	if !entry {
		return ErrRelease
	}
	return nil
}

// ValidCheckoutText checks an informational hosted checkout message.
func ValidCheckoutText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	if len(s) > 2048 || strings.TrimSpace(s) == "" || strings.ContainsAny(s, "<>") || strings.Contains(s, "{{") || strings.Contains(s, "{%") {
		return false
	}
	for _, r := range s {
		if r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return false
		}
	}
	return true
}

// SignRelease signs the exact bytes transported by the unpadded base64url envelope.
func SignRelease(r Release, key ed25519.PrivateKey, development bool) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize || r.Validate(development) != nil {
		return nil, ErrRelease
	}
	payload, err := json.Marshal(r)
	if err != nil || len(payload) > MaxReleasePayloadBytes {
		return nil, ErrRelease
	}
	encode := base64.RawURLEncoding.EncodeToString
	return json.Marshal(map[string]string{"payload": encode(payload), "signature": encode(ed25519.Sign(key, payload))})
}

// releaseMembers limits allocation before signature verification. Keep exact
// member spelling and reject duplicate fields even when they use JSON escapes.
func releaseMembers(raw []byte, limit int) (map[string]json.RawMessage, error) {
	if !utf8.Valid(raw) {
		return nil, ErrRelease
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, ErrRelease
	}
	obj := make(map[string]json.RawMessage)
	for d.More() {
		token, err := d.Token()
		name, ok := token.(string)
		if err != nil || !ok || len(obj) >= limit || obj[name] != nil {
			return nil, ErrRelease
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil, ErrRelease
		}
		obj[name] = value
	}
	if _, err := d.Token(); err != nil {
		return nil, ErrRelease
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, ErrRelease
	}
	return obj, nil
}

// VerifyRelease checks the publisher signature and app identity. The caller
// must enforce the installation's persistent sequence floor before activation.
func VerifyRelease(raw []byte, registry Registry, clientID string, development bool) (Release, error) {
	if len(raw) > MaxReleaseBytes {
		return Release{}, ErrRelease
	}
	if _, err := registry.validate(development); err != nil {
		return Release{}, err
	}
	envelope, err := releaseMembers(raw, 2)
	var body, signature string
	if err != nil || json.Unmarshal(envelope["payload"], &body) != nil || json.Unmarshal(envelope["signature"], &signature) != nil {
		return Release{}, ErrRelease
	}
	payload := decodeURL(body)
	if len(payload) > MaxReleasePayloadBytes || !ed25519.Verify(decodeURL(registry.PublicKey), payload, decodeURL(signature)) {
		return Release{}, ErrRelease
	}
	obj, err := releaseMembers(payload, 5)
	var r Release
	if err != nil || json.Unmarshal(obj["client_id"], &r.ClientID) != nil || r.ClientID != clientID ||
		json.Unmarshal(obj["sequence"], &r.Sequence) != nil || json.Unmarshal(obj["version"], &r.Version) != nil ||
		json.Unmarshal(obj["asset_url"], &r.AssetURL) != nil {
		return Release{}, ErrRelease
	}
	files, err := releaseMembers(obj["files"], MaxReleaseFiles)
	if err != nil {
		return Release{}, err
	}
	r.Files = make(map[string]string, len(files))
	for name, value := range files {
		var content string
		if value[0] != '"' || json.Unmarshal(value, &content) != nil {
			return Release{}, ErrRelease
		}
		r.Files[name] = content
	}
	if err := r.Validate(development); err != nil {
		return Release{}, err
	}
	return r, nil
}
