package seo

import (
	"net/url"
	"path"
	"strings"

	"tabcommerce.io/domain/storefront/data"
)

// CatalogAlternates projects one catalog identity in its verified directory.
// visible ranks ONLY the markets for which P3 admitted this item (lower rank
// wins when two markets claim a label). Slugs are effective decoded segments
// from the same store/source snapshot; a missing translation keeps the native
// path. Origins are applied later by HreflangLinks with the verified directory.
func CatalogAlternates(dir *data.MarketDirectory, visible map[string]int, nativePath string, slugs map[data.Context]string) []data.Alternate {
	out := []data.Alternate{}
	if dir == nil {
		return out
	}
	root, _ := path.Split(strings.TrimSuffix(nativePath, "/"))
	if nativePath != "/" && root != "/products/" && root != "/collections/" {
		return out
	}
	positions := map[string]int{}
	for _, m := range dir.Markets {
		rank, ok := visible[m.ID]
		if !ok {
			continue
		}
		for i, p := range m.Paths {
			path := nativePath
			if slug := slugs[data.Context{Market: m.ID, Locale: p.Locale}]; slug != "" {
				path = root + url.PathEscape(slug)
			}
			add := func(label string) {
				a := data.Alternate{Market: m.ID, Locale: p.Locale, Hreflang: label, URL: p.Prefix + path}
				if j, ok := positions[label]; ok {
					if rank < visible[out[j].Market] {
						out[j] = a
					}
					return
				}
				positions[label] = len(out)
				out = append(out, a)
			}
			lang, _, _ := strings.Cut(strings.ToLower(p.Locale), "_")
			if len(m.Countries) == 0 {
				add(lang)
			} else {
				for _, cc := range m.Countries {
					add(lang + "-" + cc)
				}
			}
			if m.Primary && i == 0 {
				add("x-default")
			}
		}
	}
	return out
}
