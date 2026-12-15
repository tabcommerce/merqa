package externalapp

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// ValidateDirectoryPayload checks the offline publisher's input at issuance.
// Consumers must verify the signed envelope with VerifyDirectory instead.
func ValidateDirectoryPayload(raw []byte) error {
	obj := object(raw)
	issued, err := directoryTime(field(obj, "issued_at"))
	if err != nil {
		return errDirectory
	}
	_, err = parseDirectory(context.Background(), obj, issued)
	return err
}

type DirectoryTheme struct {
	ID                    uuid.UUID
	Handle, Name, DemoURL string
	Description           map[string]string
	Cover                 DirectoryFile
	Release               DirectoryRelease
}

type DirectoryRelease struct {
	ID                  uuid.UUID
	Sequence, MinSchema int64
	Version             string
	Notes               map[string]string
	Package             DirectoryFile
}

type DirectoryFile struct {
	URL, SHA256, MediaType string
	Size                   int64
}

var themeHandle = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)
var fileDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func integer(m map[string]any, k string) int64 {
	n, _ := m[k].(json.Number)
	i, err := n.Int64()
	if err != nil {
		return -1
	}
	return i
}

func parseFile(raw any, limit int64) (DirectoryFile, bool) {
	m, _ := raw.(map[string]any)
	f := DirectoryFile{URL: field(m, "url"), SHA256: field(m, "sha256"), MediaType: field(m, "media_type"), Size: integer(m, "size")}
	_, err := ParseClientID(f.URL, false)
	return f, err == nil && fileDigest.MatchString(f.SHA256) && f.Size > 0 && f.Size <= limit
}

func parseThemes(raw any) ([]DirectoryTheme, bool) {
	list, ok := raw.([]any)
	if !ok || len(list) > 200 {
		return nil, false
	}
	ids, releases, handles := map[uuid.UUID]bool{}, map[uuid.UUID]bool{}, map[string]bool{}
	out := make([]DirectoryTheme, 0, len(list))
	for _, item := range list {
		m, _ := item.(map[string]any)
		r, _ := m["release"].(map[string]any)
		t := DirectoryTheme{Handle: field(m, "handle"), Name: field(m, "name"), DemoURL: field(m, "demo_url"), Description: boundedLabels(m["description"], 2000)}
		t.ID, _ = uuid.Parse(field(m, "id"))
		v := DirectoryRelease{Version: field(r, "version"), Sequence: integer(r, "sequence"), MinSchema: integer(r, "min_schema"), Notes: boundedLabels(r["notes"], 4000)}
		v.ID, _ = uuid.Parse(field(r, "id"))
		if t.ID == uuid.Nil || ids[t.ID] || !themeHandle.MatchString(t.Handle) || handles[t.Handle] ||
			strings.TrimSpace(t.Name) == "" || utf8.RuneCountInString(t.Name) > 100 || strings.ContainsRune(t.Name, 0) ||
			v.ID == uuid.Nil || releases[v.ID] || v.Sequence <= 0 || v.MinSchema < 0 ||
			strings.TrimSpace(v.Version) == "" || utf8.RuneCountInString(v.Version) > 64 || strings.ContainsRune(v.Version, 0) {
			return nil, false
		}
		if _, exists := m["description"]; exists && t.Description == nil {
			return nil, false
		}
		if _, exists := r["notes"]; exists && v.Notes == nil {
			return nil, false
		}
		if demo, exists := m["demo_url"]; exists && demo != "" {
			u, err := parseAddress(t.DemoURL)
			if err != nil || u.Scheme != "https" || !dnsName(u.Hostname()) {
				return nil, false
			}
		}
		if cover, exists := m["cover"]; exists {
			t.Cover, ok = parseFile(cover, 4<<20)
			if !ok {
				return nil, false
			}
			switch t.Cover.MediaType {
			case "image/jpeg", "image/png", "image/webp":
			default:
				return nil, false
			}
		}
		if v.Package, ok = parseFile(r["package"], 64<<20); !ok {
			return nil, false
		}
		t.Release = v
		ids[t.ID], releases[v.ID], handles[t.Handle] = true, true, true
		out = append(out, t)
	}
	return out, true
}
