package themes

import (
	"context"
	"strings"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
)

func requiresCustomData(ctx context.Context, mem memTheme) (bool, error) {
	required := false
	for path := range mem.docs {
		if !strings.HasPrefix(path, "templates/") || !strings.HasSuffix(path, ".json") {
			continue
		}
		prepared, err := client.Prepare(WorkerContext(ctx), mem, strings.TrimSuffix(strings.TrimPrefix(path, "templates/"), ".json"), nil)
		if err != nil {
			return false, &InvalidError{Issues: []themeproto.Issue{{Path: path, Message: err.Error()}}}
		}
		if prepared.Plan != nil {
			required = true
			break
		}
	}
	return required, nil
}
