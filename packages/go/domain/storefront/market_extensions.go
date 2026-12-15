package storefront

import (
	"strings"
	"tabcommerce.io/domain/storefront/data"
)

// WithVerifiedMarketDomains never mutates the cached Woo directory. Host
// authority is checked by the caller on each request, including after removal.
func WithVerifiedMarketDomains(dir *data.MarketDirectory, hosts []string) *data.MarketDirectory {
	out := *dir
	out.Markets = append([]data.Market{}, dir.Markets...)
	allowed := map[string]bool{}
	for _, host := range hosts {
		allowed[host] = true
	}
	for i := range out.Markets {
		if !allowed[out.Markets[i].Domain] {
			out.Markets[i].Domain = ""
		}
	}
	return &out
}

// CanonicalMarketURL is where path lives in market: an absolute URL on the
// market's own domain, or path itself for a market without one. It is ""
// when path is not a same-origin path, so a caller never redirects to it.
func CanonicalMarketURL(dir *data.MarketDirectory, market, path string) string {
	if !localPath(path) {
		return ""
	}
	for _, m := range dir.Markets {
		if m.ID == market && m.Domain != "" {
			return "https://" + m.Domain + path
		}
	}
	return path
}

// localPath reports whether a browser resolves path on the current origin.
// Browsers treat "\" like "/" and drop tabs and line breaks, so "/\host"
// and "/<tab>/host" are scheme-relative too; no control character passes.
func localPath(path string) bool {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.HasPrefix(path, `/\`) {
		return false
	}
	for i := 0; i < len(path); i++ {
		if path[i] < 0x20 || path[i] == 0x7f {
			return false
		}
	}
	return true
}

func MarketDomainHome(dir *data.MarketDirectory, host string) string {
	for _, m := range dir.Markets {
		if m.Domain != "" && m.Domain == host && len(m.Paths) > 0 {
			for _, parent := range dir.Markets {
				if parent.Domain == host && len(parent.Paths) > 0 && (parent.Primary || parent.ID == m.ParentID) {
					// Continue up the regional chain, independent of directory order.
					seen := map[string]bool{m.ID: true}
					for !seen[parent.ID] {
						seen[parent.ID] = true
						found := false
						for _, ancestor := range dir.Markets {
							if ancestor.ID == parent.ParentID && ancestor.Domain == host && len(ancestor.Paths) > 0 {
								parent = ancestor
								found = true
								break
							}
						}
						if !found {
							break
						}
					}
					return parent.Paths[0].Prefix + "/"
				}
			}
			return m.Paths[0].Prefix + "/"
		}
	}
	return ""
}

type MarketRecommendation struct {
	Market   string `json:"market"`
	Name     string `json:"name"`
	Currency string `json:"currency"`
	URL      string `json:"url"`
}

func RecommendMarket(dir *data.MarketDirectory, country, path string) *MarketRecommendation {
	if len(country) != 2 || country == "XX" || country == "T1" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return nil
	}
	current, _, _ := Resolve(dir, path)
	// A non-default URL is an explicit choice, including another language.
	if current.Prefix != "" {
		return nil
	}
	var best *data.Market
	for i := range dir.Markets {
		m := &dir.Markets[i]
		for _, c := range m.Countries {
			if c == country && len(m.Paths) > 0 && (best == nil || (best.Primary && !m.Primary) || (!m.Primary && !best.Primary && len(m.Countries) < len(best.Countries))) {
				best = m
			}
		}
	}
	if best != nil && best.ID != current.Market.ID {
		return &MarketRecommendation{Market: best.ID, Name: best.Name, Currency: best.Currency, URL: CanonicalMarketURL(dir, best.ID, best.Paths[0].Prefix+"/")}
	}
	return nil
}

// RetiredPrefixRedirect is where a path under a retired market prefix moves:
// the same rest of the path under the storefront's prefix ("" when none
// applies). The longest retired prefix matching whole path segments wins, and
// only when it is longer than the active prefix the path selects.
func RetiredPrefixRedirect(dir *data.MarketDirectory, path string) string {
	if dir == nil {
		return ""
	}
	var found *data.RetiredPrefix
	for i, p := range dir.RetiredPrefixes {
		if p.Prefix != "" && strings.HasPrefix(p.Prefix, "/") && (path == p.Prefix || strings.HasPrefix(path, p.Prefix+"/")) && (found == nil || len(p.Prefix) > len(found.Prefix)) {
			found = &dir.RetiredPrefixes[i]
		}
	}
	if found == nil {
		return ""
	}
	if active, _, _ := Resolve(dir, path); len(active.Prefix) >= len(found.Prefix) {
		return ""
	}
	target := strings.TrimSuffix(found.Target, "/")
	if target != "" && (!strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//")) {
		target = ""
	}
	rest := strings.TrimPrefix(path, found.Prefix)
	if rest == "" {
		rest = "/"
	}
	return target + rest
}

// InactiveAccountRedirect preserves historical account/payment links after a market is disabled.
func InactiveAccountRedirect(dir *data.MarketDirectory, path string) string {
	if dir == nil {
		return ""
	}
	prefix := ""
	for _, p := range dir.InactivePrefixes {
		if p != "" && strings.HasPrefix(path, p+"/") && len(p) > len(prefix) {
			prefix = p
		}
	}
	if prefix == "" {
		return ""
	}
	rest := strings.TrimPrefix(path, prefix)
	if route, _, ok := ParseRoute(rest, nil); ok && (route.Kind == "account" || route.Kind == "order_pay" || route.Kind == "order_received" || route.Kind == "recovery") {
		return rest
	}
	return ""
}
