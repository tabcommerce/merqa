package externalapp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/image/webp"
)

const MaxDirectoryBytes = 2 << 20

var errDirectory = errors.New("invalid app directory")

type Directory struct {
	Sequence            int64
	IssuedAt, ExpiresAt time.Time
	Entries             []DirectoryEntry
	Themes              []DirectoryTheme
	Revoked             []string
}

type DirectoryPublisher struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type DirectoryEntry struct {
	ClientID    string             `json:"client_id"`
	Handle      string             `json:"handle"`
	Name        string             `json:"name"`
	Publisher   DirectoryPublisher `json:"publisher"`
	Category    string             `json:"category" enum:"accounting,shipping,marketing,sales,inventory,customer_service,analytics,utilities,other"`
	Summary     map[string]string  `json:"summary"`
	PricingNote map[string]string  `json:"pricing_note"`
	ListingURL  string             `json:"listing_url"`
	PNG         []byte             `json:"-"`
}

func object(raw []byte) map[string]any {
	if !utf8.Valid(raw) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	value, err := readValue(d, 0, true)
	if err != nil {
		return nil
	}
	if _, err = d.Token(); err != io.EOF {
		return nil
	}
	obj, _ := value.(map[string]any)
	return obj
}

func field(obj map[string]any, k string) string { v, _ := obj[k].(string); return v }

func decodeURL(s string) []byte {
	if strings.ContainsAny(s, "\r\n") {
		return nil
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil {
		return nil
	}
	return b
}

// readFields decodes only the exact names requested. Unknown values still
// undergo depth and duplicate checks, without retaining their subtrees.
func readFields(d *json.Decoder, depth int, fields map[string]any) error {
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return errDirectory
	}
	seen := make(map[string]bool)
	for d.More() {
		t, err := d.Token()
		name, ok := t.(string)
		if err != nil || !ok || seen[name] {
			return errDirectory
		}
		seen[name] = true
		if dst := fields[name]; dst != nil {
			err = d.Decode(dst)
		} else {
			_, err = readValue(d, depth, false)
		}
		if err != nil {
			return errDirectory
		}
	}
	_, err := d.Token()
	return err
}

// VerifyDirectory authenticates the exact bytes before interpreting any payload fields.
// The caller must enforce the persistent sequence floor before publishing the result.
func VerifyDirectory(ctx context.Context, raw []byte, keys map[string]ed25519.PublicKey, now time.Time) (Directory, error) {
	if len(raw) > MaxDirectoryBytes || !utf8.Valid(raw) {
		return Directory{}, errDirectory
	}
	// The signatures may precede the payload. Keep their encoded bytes and
	// stream one record at a time instead of allocating an untrusted slice.
	var encoded string
	var signatures json.RawMessage
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := readFields(d, 1, map[string]any{"payload": &encoded, "signatures": &signatures}); err != nil {
		return Directory{}, errDirectory
	}
	if _, err := d.Token(); err != io.EOF {
		return Directory{}, errDirectory
	}
	payload := decodeURL(encoded)
	d = json.NewDecoder(bytes.NewReader(signatures))
	d.UseNumber()
	if t, err := d.Token(); err != nil || t != json.Delim('[') || len(payload) == 0 {
		return Directory{}, errDirectory
	}
	verified := false
	for d.More() {
		if ctx.Err() != nil {
			return Directory{}, ctx.Err()
		}
		var id, alg, sig string
		if err := readFields(d, 3, map[string]any{"key_id": &id, "alg": &alg, "sig": &sig}); err != nil {
			return Directory{}, errDirectory
		}
		key := keys[id]
		if !verified && len(key) == ed25519.PublicKeySize && alg == "ed25519" {
			verified = ed25519.Verify(key, payload, decodeURL(sig))
		}
	}
	if _, err := d.Token(); err != nil || !verified {
		return Directory{}, errDirectory
	}
	return parseDirectory(ctx, object(payload), now)
}

// time.Parse alone also accepts a one-digit hour and a decimal comma.
var utcTimestamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|\+00:00)$`)

func directoryTime(s string) (time.Time, error) {
	if !utcTimestamp.MatchString(s) {
		return time.Time{}, errDirectory
	}
	return time.Parse(time.RFC3339, s)
}

func parseDirectory(ctx context.Context, obj map[string]any, now time.Time) (Directory, error) {
	n, _ := obj["sequence"].(json.Number)
	seq, err := n.Int64()
	if obj["version"] != json.Number("1") || err != nil || seq <= 0 {
		return Directory{}, errDirectory
	}
	issued, e1 := directoryTime(field(obj, "issued_at"))
	expires, e2 := directoryTime(field(obj, "expires_at"))
	if e1 != nil || e2 != nil || !expires.After(issued) || expires.Sub(issued) > 45*24*time.Hour || issued.After(now.Add(5*time.Minute)) || !expires.After(now) {
		return Directory{}, errDirectory
	}
	entries, ok := obj["entries"].([]any)
	revoked, valid := list(obj["revoked"])
	if !ok || !valid || len(entries) > 500 || len(revoked) > 500 {
		return Directory{}, errDirectory
	}
	d := Directory{Sequence: seq, IssuedAt: issued, ExpiresAt: expires, Revoked: revoked}
	if raw, exists := obj["themes"]; exists {
		var ok bool
		if d.Themes, ok = parseThemes(raw); !ok {
			return Directory{}, errDirectory
		}
	}
	ids, handles := map[string]bool{}, map[string]bool{}
	for _, id := range revoked {
		if _, err := ParseClientID(id, false); err != nil {
			return Directory{}, errDirectory
		}
		ids[id] = true
	}
	for _, raw := range entries {
		if ctx.Err() != nil {
			return Directory{}, ctx.Err()
		}
		m, _ := raw.(map[string]any)
		entry, ok := parseEntry(m)
		if !ok || ids[entry.ClientID] || handles[entry.Handle] {
			return Directory{}, errDirectory
		}
		ids[entry.ClientID], handles[entry.Handle] = true, true
		d.Entries = append(d.Entries, entry)
	}
	return d, nil
}

func labels(v any) map[string]string { return boundedLabels(v, 280) }

func boundedLabels(v any, limit int) map[string]string {
	obj, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for lang, x := range obj {
		s, ok := x.(string)
		if !ok || lang == "" || utf8.RuneCountInString(s) > limit || strings.ContainsRune(s, 0) {
			return nil
		}
		out[lang] = s
	}
	return out
}

func parseEntry(m map[string]any) (DirectoryEntry, bool) {
	p, _ := m["publisher"].(map[string]any)
	e := DirectoryEntry{
		ClientID: field(m, "client_id"), Handle: field(m, "handle"),
		Name: field(m, "name"), Category: field(m, "category"),
		Publisher: DirectoryPublisher{Name: field(p, "name"), URL: field(p, "url")},
		Summary:   labels(m["summary"]), PricingNote: map[string]string{},
		ListingURL: field(m, "listing_url"),
	}
	if v, ok := m["pricing_note"]; ok {
		e.PricingNote = labels(v)
	}
	if _, err := ParseClientID(e.ClientID, false); err != nil || !handle.MatchString(e.Handle) || e.Summary == nil || e.PricingNote == nil {
		return e, false
	}
	switch e.Category {
	case "accounting", "shipping", "marketing", "sales", "inventory", "customer_service", "analytics", "utilities":
	default:
		e.Category = "other"
	}
	for _, s := range []string{e.Name, e.Publisher.Name} {
		if !validDisplayName(s) {
			return e, false
		}
	}
	for _, link := range []string{e.Publisher.URL, e.ListingURL} {
		if u, err := parseAddress(link); err != nil || u.Scheme != "https" || !dnsName(u.Hostname()) {
			return e, false
		}
	}
	icon, _ := m["icon"].(map[string]any)
	e.PNG = directoryIcon(icon)
	return e, true
}

func directoryIcon(m map[string]any) []byte {
	config, decode := png.DecodeConfig, png.Decode
	switch field(m, "media_type") {
	case "image/png":
	case "image/webp":
		config, decode = webp.DecodeConfig, webp.Decode
	default:
		return nil
	}
	data := field(m, "data")
	const limit = 32 << 10
	if len(data) > base64.StdEncoding.EncodedLen(limit) {
		return nil
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(data)
	if err != nil || len(raw) > limit {
		return nil
	}
	c, err := config(bytes.NewReader(raw))
	if err != nil || c.Width > 256 || c.Height > 256 {
		return nil
	}
	img, err := decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil {
		return nil
	}
	return buf.Bytes()
}
