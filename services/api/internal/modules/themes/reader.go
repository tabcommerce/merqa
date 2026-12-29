package themes

import (
	"context"
	"strings"

	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/refs"
	"tabcommerce.io/themeproto/settings"
)

// memTheme is a whole theme held in memory for validation: document bodies
// plus the asset paths (asset bodies are validated when written).
type memTheme struct {
	docs   map[string][]byte
	assets map[string]bool
}

func (m memTheme) paths() []string {
	out := make([]string, 0, len(m.docs)+len(m.assets))
	for p := range m.docs {
		if kind, err := themedev.Classify(p); err == nil && kind == themedev.Development {
			continue
		}
		out = append(out, p)
	}
	for p := range m.assets {
		out = append(out, p)
	}
	return out
}

func (m memTheme) AssetURL(_ context.Context, p string) string { return p }
func (m memTheme) FileURL(_ context.Context, p string) string  { return p }
func (m memTheme) GetIcon(ctx context.Context, name string) (string, error) {
	body, err := m.GetThemeFile(ctx, "snippets/icon-"+name+".liquid")
	if err != nil {
		return "", themeproto.ErrIconNotFound
	}
	return string(body), nil
}
func (m memTheme) ThemeFileExists(_ context.Context, p string) (bool, error) {
	if kind, err := themedev.Classify(p); err == nil && kind == themedev.Development {
		return false, nil
	}
	_, ok := m.docs[p]
	return ok || m.assets[p], nil
}
func (m memTheme) GetThemeFile(_ context.Context, p string) ([]byte, error) {
	if kind, err := themedev.Classify(p); err == nil && kind == themedev.Development {
		return nil, themeproto.ErrThemeFileNotFound
	}
	if body, ok := m.docs[p]; ok {
		return body, nil
	}
	return nil, themeproto.ErrThemeFileNotFound
}
func (m memTheme) ListFiles(_ context.Context, prefix string) ([]string, error) {
	prefix = strings.TrimSuffix(prefix, "/") + "/"
	var out []string
	for _, p := range m.paths() {
		if strings.HasPrefix(p, prefix) && !strings.Contains(strings.TrimPrefix(p, prefix), "/") {
			out = append(out, p)
		}
	}
	return out, nil
}

// WorkerContext preserves an injected executor (HTTP bootstrap or tests).
// Direct callers such as store init use the same process-wide pool, lazily.
func WorkerContext(ctx context.Context) context.Context {
	if client.ExecutorFrom(ctx) != nil {
		return ctx
	}
	return client.WithExecutor(ctx, func(ctx context.Context, tenant string, build func() ([]byte, error)) ([]byte, error) {
		pool, err := renderworker.Shared()
		if err != nil {
			return nil, err
		}
		return pool.Run(ctx, tenant, build)
	})
}

func (m memTheme) validate(ctx context.Context) ([]themeproto.Issue, error) {
	// The checkout switch is read by Storefront, outside the Liquid renderer.
	const path = "config/settings_data.json"
	if body, ok := m.docs[path]; ok {
		if _, err := settings.ParseCheckoutPresentation(body); err != nil {
			return []themeproto.Issue{{Path: path, Message: err.Error()}}, nil
		}
	}
	return client.Validate(WorkerContext(ctx), m, m.paths())
}

func previewRefs(ctx context.Context, mem memTheme) ([]refs.Ref, error) {
	prepared, err := client.Prepare(WorkerContext(ctx), mem, "index", nil)
	return prepared.Refs, err
}
