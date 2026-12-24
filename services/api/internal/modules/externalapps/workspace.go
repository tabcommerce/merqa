package externalapps

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type AppConnection struct {
	Name         string `json:"name"`
	Connected    bool   `json:"connected"`
	Enabled      bool   `json:"enabled"`
	SettingsPath string `json:"settings_path"`
}

type AppWorkspace struct {
	Installed     []ExternalApp   `json:"installed"`
	Connections   []AppConnection `json:"connections"`
	DirectoryPath string          `json:"directory_path"`
}

// Workspace does not contact the optional directory or any app host.
func (s *Service) Workspace(ctx context.Context, user, store uuid.UUID) (AppWorkspace, error) {
	var out AppWorkspace
	q := sqlc.New(s.db)
	if err := requireOwner(ctx, q, user); err != nil {
		return out, err
	}
	apps, err := s.listLocal(ctx, q, store)
	if err != nil {
		return out, err
	}
	c, err := q.AppConnections(ctx)
	if err != nil {
		return out, err
	}
	out.Installed = slices.DeleteFunc(apps, func(a ExternalApp) bool { return a.State != "installed" })
	out.Connections = []AppConnection{
		{"Klaviyo", c.Klaviyo, c.KlaviyoEnabled, "/settings/integrations/klaviyo"},
		{"Shippo", c.Shippo, c.Shippo, "/settings/shipping#label-providers"},
	}
	out.DirectoryPath = "/api/v1/external-apps/directory"
	return out, nil
}
