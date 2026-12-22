package sites

import (
	"context"
	"net/url"
	"strings"

	"tabcommerce.io/platform/config"
	platformhttp "tabcommerce.io/platform/http"
)

type previewKey struct{}
type RequestPreview struct {
	Preview
	token, shop, origin string
	Prefix              string
	Resources           string
}

func CurrentPreview(ctx context.Context) (RequestPreview, bool) {
	p, ok := ctx.Value(previewKey{}).(RequestPreview)
	return p, ok
}

// AuthorizePreview authenticates every request, including direct media reads.
// A media request needs no overlay object or theme rendering. Origin is the one
// the preview request came to.
func (s *Service) AuthorizePreview(ctx context.Context, token, shop, origin string, media bool) (context.Context, error) {
	if token == "" {
		return ctx, ErrPreviewExpired
	}
	session, err := s.loadPreview(ctx, token, !media)
	if err != nil {
		return ctx, err
	}
	p := RequestPreview{Preview: session, token: token, shop: shop, origin: origin}
	if frame, fixed := platformhttp.PreviewFrom(ctx); fixed && frame.Merchant {
		p.Resources = frame.Resources
	} else if fixed {
		p.Prefix = config.PreviewPrefix + token
	}
	return context.WithValue(ctx, previewKey{}, p), nil
}

// MediaURL scopes only native media. Never forward a bearer to another origin.
// The address is absolute: a theme may pass it to its stylesheet in a custom
// property (a swatch), where a path resolves on the theme assets' origin.
func MediaURL(ctx context.Context, raw string) string {
	p, ok := CurrentPreview(ctx)
	if !ok || raw == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || !strings.HasPrefix(u.EscapedPath(), "/media/") ||
		((u.Host != "" || u.Scheme != "") && u.Scheme+"://"+u.Host != p.shop) {
		return raw
	}
	return p.origin + p.Prefix + p.Resources + u.RequestURI()
}
