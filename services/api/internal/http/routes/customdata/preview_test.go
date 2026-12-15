package customdata

import (
	"context"
	"errors"

	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/api/internal/modules/editor"
	"tabcommerce.io/api/internal/modules/themes"
)

func TestObjectPreviewErrorStatuses(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
	}{
		{"online store pages disabled", editor.ErrObjectNotPreviewable, 422},
		{"entry missing", pgx.ErrNoRows, 404},
		{"preview quota full", editor.ErrPreviewQuota, 429},
		{"theme missing", themes.ErrNotFound, 404},
		{"session target missing", editor.ErrNotFound, 404},
		{"store exited", themes.ErrStoreExited, 409},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := mapError(c.err)
			var status huma.StatusError
			if !errors.As(err, &status) || status.GetStatus() != c.status {
				t.Fatalf("got %v, want status %d", err, c.status)
			}
		})
	}
}

func TestNativePreviewUnavailable(t *testing.T) {
	ctx := identity.WithStore(context.Background(), uuid.New(), uuid.New())
	in := &ObjectPreviewInput{ID: "9"}
	in.Body.ThemeID = uuid.New()
	_, err := NewHandler(customdata.New(customdata.Deps{})).ObjectPreview(ctx, in)
	var status huma.StatusError
	if !errors.As(err, &status) || status.GetStatus() != 422 {
		t.Fatal(err)
	}
}
