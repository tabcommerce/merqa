// Package builtinapps describes approved app capabilities without loading executable code.
package builtinapps

import "context"

type Extension struct {
	Type           string `json:"type"`
	Target         string `json:"target"`
	DefaultEnabled bool   `json:"default_enabled"`
}

type App struct {
	Handle          string      `json:"handle"`
	Enabled         bool        `json:"enabled"`
	AdminPath       string      `json:"admin_path"`
	ThemeExtensions []Extension `json:"theme_extensions"`
}

type Provider interface {
	App(context.Context) (App, error)
}

func Catalog(ctx context.Context, providers ...Provider) ([]App, error) {
	apps := make([]App, 0, len(providers))
	for _, provider := range providers {
		app, err := provider.App(ctx)
		if err != nil {
			return nil, err
		}
		apps = append(apps, app)
	}
	return apps, nil
}
