package placements

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"tabcommerce.io/domain/placements/internal/placementdb"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/themeproto"
)

var identifier = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var templateName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)

func checkoutTarget(target string) bool {
	return target == "checkout.summary" || target == "checkout.shipping" || target == "checkout.thank_you"
}

func validTarget(target, template string) bool {
	if target == "theme.block" {
		base, _, _ := strings.Cut(template, ".")
		return templateName.MatchString(template) && !strings.Contains(template, "..") && !storefront.PrivateSectionKind(base)
	}
	return template == "" && (target == "theme.embed" || checkoutTarget(target))
}

func (p AppPlacement) valid(checkout bool, r externalapp.Release) bool {
	if _, ok := r.Files[p.Path]; !ok || !identifier.MatchString(p.ID) || !validTarget(p.Target, p.Template) || checkout != checkoutTarget(p.Target) {
		return false
	}
	if checkout {
		return strings.HasPrefix(p.Path, "checkout/") && p.Position == "" && p.Section == "" && p.Index == 0 && len(p.Settings) == 0
	}
	raw, err := json.Marshal(p.Settings)
	if !strings.HasPrefix(p.Path, "blocks/") || err != nil || len(raw) > 8192 || bytes.Contains(raw, []byte(`\u0000`)) {
		return false
	}
	if p.Target == "theme.embed" {
		return (p.Position == "head" || p.Position == "body_end") && p.Section == "" && p.Index == 0
	}
	return p.Position == "" && (p.Section == "" || identifier.MatchString(p.Section)) && p.Index >= 0 && p.Index <= themeproto.MaxBlocksPerSection
}

func (s *Service) release(clientID string, raw []byte) (externalapp.Release, bool) {
	var r externalapp.Release
	ok := json.Unmarshal(raw, &r) == nil && r.ClientID == clientID && r.Validate(s.development) == nil
	return r, ok
}

func (s *Service) Catalog(ctx context.Context, owner uuid.UUID, target, template string) ([]PlacementExtension, error) {
	q := placementdb.New(s.db)
	if err := authorize(ctx, q, owner, ""); err != nil {
		return nil, err
	}
	if !(target == "" && template == "" || target == "theme.block" && template == "") && !validTarget(target, template) {
		return nil, ErrInvalid
	}
	rows, err := q.ListInstallations(ctx, placementdb.ListInstallationsParams{AllApps: true})
	if err != nil {
		return nil, err
	}
	out := []PlacementExtension{}
	for _, row := range rows {
		r, ok := s.release(row.ClientID, row.Release)
		if !ok {
			continue
		}
		for _, path := range slices.Sorted(maps.Keys(r.Files)) {
			e := PlacementExtension{InstallationID: row.ID, Version: r.Version, Sequence: r.Sequence, Path: path}
			switch {
			case strings.HasPrefix(path, "blocks/"):
				e.Targets = []string{"theme.block", "theme.embed"}
				name := strings.TrimSuffix(strings.TrimPrefix(path, "blocks/"), ".liquid")
				if schema, ok := r.Files["schema/"+name+".json"]; ok {
					e.Schema = json.RawMessage(schema)
				}
			case strings.HasPrefix(path, "checkout/"):
				e.Targets = []string{"checkout.summary", "checkout.shipping", "checkout.thank_you"}
			default:
				continue
			}
			if target == "" || slices.Contains(e.Targets, target) {
				out = append(out, e)
			}
		}
	}
	return out, nil
}

// Theme resolves a trusted live theme ID and a public template in a single
// database snapshot. Omit unavailable entries independently of their siblings.
func (s *Service) Theme(ctx context.Context, theme uuid.UUID, template string) (*themeproto.AppExtensions, error) {
	if !validTarget("theme.block", template) {
		return nil, nil
	}
	rows, err := placementdb.New(s.db).ThemePackages(ctx, placementdb.ThemePackagesParams{ThemeID: theme, Template: template})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	var published []AppPlacement
	if err = json.Unmarshal(rows[0].Published, &published); err != nil {
		return nil, err
	}
	active := make(map[uuid.UUID]externalapp.Release, len(rows))
	for _, row := range rows {
		if r, ok := s.release(row.ClientID, row.Release); ok {
			active[row.ID] = r
		}
	}
	out := &themeproto.AppExtensions{Packages: map[string]themeproto.AppPackage{}}
	budget := 8 << 20
	for _, p := range published {
		r, ok := active[p.InstallationID]
		if !ok || p.Disabled || (p.Target == "theme.block" && p.Template != template) || !p.valid(false, r) {
			continue
		}
		id := p.InstallationID.String()
		if _, exists := out.Packages[id]; !exists {
			files := map[string]string{}
			size := 0
			for path, body := range r.Files {
				if !strings.HasPrefix(path, "checkout/") {
					files[path] = body
					size += len(body)
				}
			}
			if size > budget {
				continue
			}
			budget -= size
			out.Packages[id] = themeproto.AppPackage{Sequence: r.Sequence, Version: r.Version, AssetURL: r.AssetURL, Files: files}
		}
		out.Placements = append(out.Placements, themeproto.AppPlacement{ID: p.ID, Package: id, Path: p.Path, Target: p.Target, Section: p.Section, Index: p.Index, Position: p.Position, Settings: p.Settings})
	}
	if len(out.Placements) == 0 {
		return nil, nil
	}
	return out, nil
}

func (s *Service) Checkout(ctx context.Context, target string) ([]string, error) {
	if !checkoutTarget(target) {
		return nil, ErrInvalid
	}
	notices, err := placementdb.New(s.db).CheckoutNotices(ctx, target)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, n := range notices {
		if externalapp.ValidCheckoutText(n) {
			out = append(out, n)
		}
	}
	return out, nil
}
