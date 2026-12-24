package platformhttp

import "context"

// FixedPreview is set by the HTTP router for capability links and authenticated merchant previews.
type FixedPreview struct {
	Token     string
	Merchant  bool
	Resources string
}
type previewKey struct{}

func WithFixedPreview(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, previewKey{}, FixedPreview{Token: token})
}
func PreviewFrom(ctx context.Context) (FixedPreview, bool) {
	p, ok := ctx.Value(previewKey{}).(FixedPreview)
	return p, ok
}

// WithMerchantPreview keeps navigation on ordinary storefront paths.
func WithMerchantPreview(ctx context.Context, token, resources string) context.Context {
	return context.WithValue(ctx, previewKey{}, FixedPreview{Token: token, Merchant: true, Resources: resources})
}

// ScriptSources belongs to one HTTP response. Only the storefront renderer
// supplies theme paths and signed asset bases for the completed page.
type ScriptSources struct {
	Paths           []string
	ExtensionAssets []string
}
type scriptKey struct{}

func WithScriptSources(ctx context.Context, s *ScriptSources) context.Context {
	return context.WithValue(ctx, scriptKey{}, s)
}
func SetScriptSources(ctx context.Context, paths, extensionAssets []string) {
	if s, ok := ctx.Value(scriptKey{}).(*ScriptSources); ok {
		s.Paths = paths
		s.ExtensionAssets = extensionAssets
	}
}
