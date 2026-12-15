package platformhttp

import "context"

// FixedPreview marks a request routed by a dedicated listener or reserved
// hostname. A Host port or path on the live listener never sets it.
type FixedPreview struct{ Token string }
type previewKey struct{}

func WithFixedPreview(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, previewKey{}, FixedPreview{token})
}
func PreviewFrom(ctx context.Context) (FixedPreview, bool) {
	p, ok := ctx.Value(previewKey{}).(FixedPreview)
	return p, ok
}
