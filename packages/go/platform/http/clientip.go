package platformhttp

import (
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/platform/clientip"
)

// ClientKey is the rate-limit key of the client behind a Huma request: its
// address as the resolver trusts it, IPv6 grouped by /64.
func ClientKey(ctx huma.Context, resolver clientip.Resolver) string {
	header := resolver.Header()
	var forwarded []string
	ctx.EachHeader(func(name, value string) {
		if strings.EqualFold(name, header) {
			forwarded = append(forwarded, value)
		}
	})
	return resolver.Key(ctx.RemoteAddr(), forwarded)
}
