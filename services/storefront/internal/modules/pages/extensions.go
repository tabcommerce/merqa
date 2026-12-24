package pages

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/storefront/internal/modules/lastgood"
	"tabcommerce.io/themeproto"
)

// Only negotiated public renders may receive app source. The live theme key
// is set by the storefront host. The resolver checks the primary theme again.
func (s *Service) appExtensions(ctx context.Context, version int, req Request, route Route, template string) *themeproto.AppExtensions {
	if (version != 1 && version != 2) || req.Fresh || storefront.PrivateSectionKind(route.Kind) || s.deps.AppExtensions == nil {
		return nil
	}
	raw, _, ok := strings.Cut(req.ThemeKey, "/")
	if !ok {
		return nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return nil
	}
	lookup, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	batch, err := s.deps.AppExtensions(lookup, id, template)
	if err != nil {
		lastgood.Mark(ctx)
		return nil
	}
	return batch
}

// Resolve only reported IDs against the exact published placements sent
// to the worker. A retry without extensions clears the batch.
func extensionAssets(version int, batch *themeproto.AppExtensions, used []string) []string {
	if version != 2 || batch == nil || len(used) == 0 {
		return nil
	}
	var assets []string
	for _, p := range batch.Placements {
		if pkg, ok := batch.Packages[p.Package]; ok && slices.Contains(used, p.Package) && !slices.Contains(assets, pkg.AssetURL) {
			assets = append(assets, pkg.AssetURL)
		}
	}
	return assets
}
