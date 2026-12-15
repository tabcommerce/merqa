// Package fonts loads the font library families a page uses for the
// renderer (architecture §4.4.1).
package fonts

import (
	"context"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"

	"tabcommerce.io/storefront/internal/modules/lastgood"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	themefonts "tabcommerce.io/themeproto/fonts"
)

type Deps struct {
	Queries *sqlc.Queries
	// AssetsBaseURL serves asset bodies: <base>/<sha256>/<file name>.
	AssetsBaseURL string
	// Outage is shared with the other reads of the database; nil gives this service its own.
	Outage *lastgood.Outage
}

type Service struct {
	deps Deps
	// last is what Library last read per store and set of handles, for while
	// PostgreSQL cannot be reached (package lastgood).
	last *lastgood.Memory[string, map[string]themefonts.FontFamily]
}

func New(deps Deps) *Service {
	if deps.Outage == nil {
		deps.Outage = &lastgood.Outage{}
	}
	return &Service{deps: deps, last: lastgood.New[string, map[string]themefonts.FontFamily](deps.Outage, "font library", 4096)}
}

// Library returns the families keyed by handle; unknown handles are left
// out (they render with their fallback).
//
// ponytail: one indexed query per render, no cache — store uploads add
// styles to a family, so a cache would need invalidation. Upgrade path: an
// LRU keyed by (store, handle, font_families.updated_at) if profiles show it.
func (s *Service) Library(ctx context.Context, store uuid.UUID, handles []string) (map[string]themefonts.FontFamily, error) {
	if len(handles) == 0 {
		return nil, nil
	}
	sorted := append([]string(nil), handles...)
	sort.Strings(sorted)
	return s.last.Read(ctx, store.String()+"\x00"+strings.Join(sorted, "\x00"), func(ctx context.Context) (map[string]themefonts.FontFamily, error) {
		return s.library(ctx, store, handles)
	})
}

func (s *Service) library(ctx context.Context, store uuid.UUID, handles []string) (map[string]themefonts.FontFamily, error) {
	rows, err := s.deps.Queries.LibraryFontFaces(ctx, handles)
	if err != nil {
		return nil, err
	}
	out := map[string]themefonts.FontFamily{}
	for _, row := range rows {
		family := out[row.Handle]
		family.Handle, family.Name, family.Fallback = row.Handle, row.Name, row.Fallback
		letter := "n"
		if row.Style == "italic" {
			letter = "i"
		}
		name := fmt.Sprintf("%s-%s%d-%s.%s", row.Handle, letter, row.Weight/100, row.Subset, row.Format)
		family.Faces = append(family.Faces, themefonts.FontFace{
			Style: row.Style, Weight: int(row.Weight), Subset: row.Subset, UnicodeRange: row.UnicodeRange, Format: row.Format,
			URL: strings.TrimRight(s.deps.AssetsBaseURL, "/") + "/" + hex.EncodeToString(row.Sha256) + "/" + name,
		})
		out[row.Handle] = family
	}
	return out, nil
}
