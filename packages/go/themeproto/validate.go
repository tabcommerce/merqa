package themeproto

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// Issue is one reason a theme cannot be saved. Path is the theme file;
// Pointer, when set, is a JSON pointer inside it.
type Issue struct {
	Path    string `json:"path"`
	Pointer string `json:"pointer,omitempty"`
	Message string `json:"message"`
}

// Theme-wide limits. They keep any saved theme inside the render budget.
const (
	MaxFileBytes        = 1 << 20
	MaxAssetBytes       = 10 << 20
	MaxFiles            = 2000
	MaxSectionsPerFile  = 40
	MaxBlocksPerSection = 50
	MaxSectionIDLength  = 64
	maxPathLength       = 200
)

// ContractVersion is the theme contract this engine renders: the document
// format, Liquid objects and editor attributes (architecture §4.1). Themes
// declare it as theme_info.theme_contract_version in settings_schema.json.
const ContractVersion = 1

// ValidatePath checks a theme file path against the theme layout: known
// top-level directories, no traversal, expected extensions.
func ValidatePath(p string) error {
	if len(p) == 0 || len(p) > maxPathLength {
		return fmt.Errorf("path must be 1-%d characters", maxPathLength)
	}
	if path.Clean("/"+p) != "/"+p {
		return fmt.Errorf("path must be clean and relative")
	}
	parts := strings.Split(p, "/")
	for _, part := range parts {
		if !segmentPattern.MatchString(part) {
			return fmt.Errorf("invalid path segment %q", part)
		}
	}
	dir, name := parts[0], parts[len(parts)-1]
	ext := path.Ext(name)
	switch {
	case dir == "templates" && len(parts) == 2, dir == "templates" && len(parts) == 3 && parts[1] == "customers":
		if ext == ".json" || ext == ".liquid" {
			return nil
		}
	case len(parts) != 2:
		return fmt.Errorf("theme files live one level below their directory")
	case dir == "layout", dir == "snippets", dir == "blocks":
		if ext == ".liquid" {
			return nil
		}
	case dir == "sections":
		if ext == ".liquid" || ext == ".json" {
			return nil
		}
	case dir == "config":
		if name == "settings_schema.json" || name == "settings_data.json" || name == "checkout.json" || name == "accounts.json" || contentFileName.MatchString(name) ||
			name == "markets.json" || contextSettingsName.MatchString(name) {
			return nil
		}
		return fmt.Errorf("unknown config file %q", name)
	case dir == "locales":
		if ext == ".json" {
			return nil
		}
	case dir == "assets":
		if ext == ".liquid" || strings.HasSuffix(name, ".liquid") {
			return fmt.Errorf("assets are served as-is; rendered assets (%s) are not supported", name)
		}
		if ext != "" {
			return nil
		}
	default:
		return fmt.Errorf("unknown theme directory %q", dir)
	}
	return fmt.Errorf("unexpected file type for %s/", dir)
}

// IsAsset reports whether a theme path is served as a static asset (R2)
// rather than read by the renderer.
func IsAsset(p string) bool { return strings.HasPrefix(p, "assets/") }

var (
	segmentPattern      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
	contextSettingsName = regexp.MustCompile(`^settings_data\.context\.([a-z][a-z0-9-]{0,31})\.json$`)
)
var contentFileName = regexp.MustCompile(`^content\.[a-z]{2,3}(_[A-Z]{2})?\.json$`)

type ValidationError = Issue

var cssURL = regexp.MustCompile(`url\(\s*['"]?([^'")\s]*)`)

// ValidateAsset checks an asset before storage. Only its path and URLs
// are included in a worker snapshot.
func ValidateAsset(p string, body []byte) []Issue {
	if err := ValidatePath(p); err != nil {
		return []Issue{{Path: p, Message: err.Error()}}
	}
	if !IsAsset(p) {
		return []Issue{{Path: p, Message: "not an asset path"}}
	}
	if len(body) > MaxAssetBytes {
		return []Issue{{Path: p, Message: fmt.Sprintf("file exceeds %d bytes", MaxAssetBytes)}}
	}
	if !strings.HasSuffix(p, ".css") {
		return nil
	}
	var issues []Issue
	for _, m := range cssURL.FindAllSubmatch(body, -1) {
		ref := string(m[1])
		switch {
		case ref == "", strings.HasPrefix(ref, "data:"), strings.HasPrefix(ref, "https://"),
			strings.HasPrefix(ref, "http://"), strings.HasPrefix(ref, "//"), strings.HasPrefix(ref, "#"):
		default:
			issues = append(issues, Issue{Path: p, Message: fmt.Sprintf("url(%s): assets cannot reference other assets by relative path; load them with asset_url in Liquid", ref)})
		}
	}
	return issues
}
