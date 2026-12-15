package config

import "strings"

// FeedsOrigin uses the storefront's primary exact host unless the operator names a dedicated origin.
func FeedsOrigin() string {
	if origin := String("FEEDS_PUBLIC_ORIGIN", ""); origin != "" {
		return origin
	}
	if host := String("SHOP_HOST", ""); host != "" {
		return "https://" + host
	}
	for host := range strings.SplitSeq(String("MERQA_STOREFRONT_HOSTS", ""), ",") {
		host = strings.TrimSpace(host)
		if host != "" && !strings.Contains(host, "*") {
			return "https://" + host
		}
	}
	return ""
}
