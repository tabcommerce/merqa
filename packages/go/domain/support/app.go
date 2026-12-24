package support

import (
	"context"

	"tabcommerce.io/domain/builtinapps"
)

// App declares the extension owned by this app. Themes only store instances.
func (s *Service) App(ctx context.Context) (builtinapps.App, error) {
	enabled, err := s.Enabled(ctx)
	if err != nil {
		return builtinapps.App{}, err
	}
	return builtinapps.App{
		Handle: "support", Enabled: enabled, AdminPath: "/admin/apps/support",
		ThemeExtensions: []builtinapps.Extension{{Type: "app://support/blocks/chat", Target: "body", DefaultEnabled: false}},
	}, nil
}
