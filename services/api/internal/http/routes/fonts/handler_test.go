package fonts

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
)

func TestFontSearchCursorOutOfRange(t *testing.T) {
	h := NewHandler(nil, nil) // a refused cursor never reaches the service
	for _, cursor := range []string{"9999999999", "2147483648", "100001"} {
		_, err := h.search(context.Background(), uuid.New(), &searchInput{Cursor: cursor})
		var status huma.StatusError
		if !errors.As(err, &status) || status.GetStatus() != http.StatusUnprocessableEntity {
			t.Fatalf("cursor %s: %v", cursor, err)
		}
	}
}
