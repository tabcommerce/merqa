package fonts

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	protofonts "tabcommerce.io/themeproto/fonts"
)

// Subsets imported for every platform family.
//
// ponytail: latin and latin-ext only, which covers the storefront languages
// the starter ships. Upgrade path: a per-family subset list in the import
// request; rendering already emits one @font-face per subset.
var Subsets = []string{"latin", "latin-ext"}

// Family is a font family ready to store: its metadata and one face per
// style, weight and subset, each with its file.
type Family struct {
	Handle   string
	Name     string
	Category string
	Fallback string
	License  string
	// Source names where it came from and which release, e.g.
	// "fontsource:inter@5.3.0"; an unchanged Source means nothing to import.
	Source string
	Faces  []Face
}

// Face is one file of a family.
type Face struct {
	Style        string // normal | italic
	Weight       int
	Subset       string
	UnicodeRange string
	Format       string // woff2 | woff
	SHA256       [32]byte
	Body         []byte
}

// Fontsource reads families from Fontsource (fontsource.org), which
// publishes the Google Fonts and other open-licensed families with their
// license, category, per-subset unicode ranges and WOFF2 files.
type Fontsource struct {
	HTTP *http.Client
	// API defaults to https://api.fontsource.org/v1/fonts.
	API string
	// Files must be served from these hosts (defaults to Fontsource's CDN).
	FileHosts []string
}

var fontsourceID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type fontsourceMeta struct {
	ID           string                                          `json:"id"`
	Family       string                                          `json:"family"`
	Category     string                                          `json:"category"`
	License      string                                          `json:"license"`
	NPMVersion   string                                          `json:"npmVersion"`
	Weights      []int                                           `json:"weights"`
	Styles       []string                                        `json:"styles"`
	UnicodeRange map[string]string                               `json:"unicodeRange"`
	Variants     map[string]map[string]map[string]fontsourceFile `json:"variants"`
}

type fontsourceFile struct {
	URL struct {
		WOFF2 string `json:"woff2"`
	} `json:"url"`
}

var categoryOf = map[string]string{
	"sans-serif": "sans_serif", "serif": "serif", "display": "display",
	"handwriting": "handwriting", "monospace": "monospace",
}

// Source is the Source a family would get, without downloading files: the
// importer compares it with what is stored to skip unchanged families.
func (c Fontsource) Source(ctx context.Context, id string) (string, error) {
	meta, err := c.meta(ctx, id)
	if err != nil {
		return "", err
	}
	return "fontsource:" + meta.ID + "@" + meta.NPMVersion, nil
}

// Fetch reads a family's metadata and downloads its files, checking each.
func (c Fontsource) Fetch(ctx context.Context, id string) (Family, error) {
	meta, err := c.meta(ctx, id)
	if err != nil {
		return Family{}, err
	}
	category, ok := categoryOf[meta.Category]
	if !ok {
		return Family{}, fmt.Errorf("fonts: %s has unknown category %q", id, meta.Category)
	}
	if !Licenses[meta.License] {
		return Family{}, fmt.Errorf("fonts: %s is licensed %q; the library accepts %s", id, meta.License, licenseList())
	}
	family := Family{
		Handle: PlatformHandle(meta.ID), Name: meta.Family, Category: category, Fallback: Fallbacks[category],
		License: meta.License, Source: "fontsource:" + meta.ID + "@" + meta.NPMVersion,
	}
	if !ValidPlatformHandle(family.Handle) || !ValidName(family.Name) {
		return Family{}, fmt.Errorf("fonts: %s has an unusable id or name", id)
	}
	for _, subset := range Subsets {
		if r := meta.UnicodeRange[subset]; r != "" && !protofonts.ValidUnicodeRange(r) {
			return Family{}, fmt.Errorf("fonts: %s %s has an unusable unicode range", id, subset)
		}
	}
	weights := make([]string, 0, len(meta.Variants))
	for w := range meta.Variants {
		weights = append(weights, w)
	}
	sort.Strings(weights)
	for _, w := range weights {
		weight, err := strconv.Atoi(w)
		if err != nil || weight < 100 || weight > 900 || weight%100 != 0 {
			continue // variable-axis entries ("wght") and odd weights
		}
		for _, style := range []string{"normal", "italic"} {
			subsets := meta.Variants[w][style]
			for _, subset := range Subsets {
				file, ok := subsets[subset]
				if !ok || file.URL.WOFF2 == "" {
					continue
				}
				body, err := c.download(ctx, file.URL.WOFF2)
				if err != nil {
					return Family{}, fmt.Errorf("fonts: %s %d %s %s: %w", id, weight, style, subset, err)
				}
				format, err := CheckFile(body)
				if err != nil {
					return Family{}, fmt.Errorf("fonts: %s %d %s %s: %w", id, weight, style, subset, err)
				}
				family.Faces = append(family.Faces, Face{
					Style: style, Weight: weight, Subset: subset, UnicodeRange: meta.UnicodeRange[subset],
					Format: format, SHA256: sha256.Sum256(body), Body: body,
				})
			}
		}
	}
	if len(family.Faces) == 0 {
		return Family{}, fmt.Errorf("fonts: %s has no %s files", id, strings.Join(Subsets, " or "))
	}
	return family, nil
}

func (c Fontsource) meta(ctx context.Context, id string) (fontsourceMeta, error) {
	if !fontsourceID.MatchString(id) {
		return fontsourceMeta{}, fmt.Errorf("fonts: %q is not a Fontsource id", id)
	}
	api := c.API
	if api == "" {
		api = "https://api.fontsource.org/v1/fonts"
	}
	raw := strings.TrimRight(api, "/") + "/" + id
	u, err := url.Parse(raw)
	if err != nil {
		return fontsourceMeta{}, err
	}
	body, err := c.get(ctx, raw, 1<<20, []string{u.Host})
	if err != nil {
		return fontsourceMeta{}, err
	}
	var meta fontsourceMeta
	if err := json.Unmarshal(body, &meta); err != nil {
		return fontsourceMeta{}, fmt.Errorf("fonts: %s metadata: %w", id, err)
	}
	if meta.ID != id || meta.NPMVersion == "" {
		return fontsourceMeta{}, fmt.Errorf("fonts: %s metadata is incomplete", id)
	}
	return meta, nil
}

func (c Fontsource) download(ctx context.Context, raw string) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" && !(u.Scheme == "http" && len(c.FileHosts) > 0) {
		return nil, fmt.Errorf("file URL %q is not https", raw)
	}
	hosts := c.FileHosts
	if len(hosts) == 0 {
		hosts = []string{"cdn.jsdelivr.net"}
	}
	if !slices.Contains(hosts, u.Host) {
		return nil, fmt.Errorf("file host %q is not allowed", u.Host)
	}
	return c.get(ctx, raw, MaxFileBytes+1, hosts)
}

// maxRedirects bounds the redirects one Fontsource request follows.
const maxRedirects = 5

// get reads raw, following redirects only to the given hosts with the
// scheme raw started with: the first URL's host check is repeated for every
// redirect. The caller's client is not changed.
func (c Fontsource) get(ctx context.Context, raw string, limit int64, hosts []string) ([]byte, error) {
	base := c.HTTP
	if base == nil {
		base = http.DefaultClient
	}
	client := *base
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("fonts: more than %d redirects", maxRedirects)
		}
		if req.URL.Scheme != via[0].URL.Scheme || !slices.Contains(hosts, req.URL.Host) {
			return fmt.Errorf("fonts: redirect to host %q is not allowed", req.URL.Host)
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", raw, res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) >= limit {
		return nil, ErrTooLarge
	}
	return body, nil
}

func licenseList() string {
	out := make([]string, 0, len(Licenses))
	for l := range Licenses {
		out = append(out, l)
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}
