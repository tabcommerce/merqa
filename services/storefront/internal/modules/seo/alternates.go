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
	return localizedAlternates(dir, visible, nativePath, slugs, nil)
}

func localizedAlternates(dir *data.MarketDirectory, visible map[string]int, nativePath string, slugs, parents map[data.Context]string) []data.Alternate {
	out := []data.Alternate{}
	if dir == nil {
		return out
	}
	root, leaf := path.Split(nativePath)
	if nativePath != "/" && root != "/products/" && root != "/collections/" && !strings.HasPrefix(root, "/blogs/") && !strings.HasPrefix(root, "/pages/") {
		return out
	}
	positions := map[string]int{}
	for _, m := range dir.Markets {
		rank, ok := visible[m.ID]
		if !ok {
			continue
		}
		for i, p := range m.Paths {
			key := data.Context{Market: m.ID, Locale: p.Locale}
			prefix, segment := root, leaf
			if slug := slugs[key]; slug != "" {
				segment = url.PathEscape(slug)
			}
			if blog := parents[key]; blog != "" {
				prefix = data.BlogPath(blog) + "/"
			}
			target := prefix + segment

			add := func(label string) {
				a := data.Alternate{Market: m.ID, Locale: p.Locale, Hreflang: label, URL: p.Prefix + target}
				if j, ok := positions[label]; ok {
					if rank < visible[out[j].Market] || (rank == visible[out[j].Market] && m.ID < out[j].Market) {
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
					country, _, _ := strings.Cut(cc, ":")
					add(lang + "-" + country)
				}
			}
			if m.Primary && i == 0 {
				add("x-default")
			}
		}
	}
	return out
}
