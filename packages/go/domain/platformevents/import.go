package platformevents

import "context"

type importContextKey struct{}

// WithImportContext suppresses per-object changes while applying one historical import page.
func WithImportContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, importContextKey{}, true)
}
