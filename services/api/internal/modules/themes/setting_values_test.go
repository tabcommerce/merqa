package themes

import (
	"context"
	"errors"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

// A select value saved before value checks existed (the image-reveal preset
// shipped "size":"lead") keeps the theme saveable; a new invalid value is
// refused.
func TestSaveKeepsStoredOutOfSchemaValues(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	stored := `{"sections":{"r":{"type":"image-reveal","blocks":{"t":{"type":"text","settings":{"text":"<p>Hi</p>","size":"lead"}}},"block_order":["t"]}},"order":["r"]}`
	if err := s.writeFiles(ctx, sqlc.New(pool), store, th.ID, map[string][]byte{"templates/page.json": []byte(stored)}); err != nil {
		t.Fatal(err)
	}

	edit(t, s, store, th.ID, "templates/index.json", `{"sections":{},"order":[]}`)

	page := doc(t, s, store, th.ID, "templates/page.json")
	changed := strings.Replace(stored, `"lead"`, `"huge"`, 1)
	_, _, err = s.Save(ctx, store, th.ID, []Change{{Path: "templates/page.json", Content: []byte(changed), ExpectedSHA256: page.SHA256}})
	var invalid *InvalidError
	if !errors.As(err, &invalid) || len(invalid.Issues) != 1 || invalid.Issues[0].Pointer != "/sections/r/blocks/t/settings/size" {
		t.Fatalf("a new out-of-schema value must be refused: %v", err)
	}
}
