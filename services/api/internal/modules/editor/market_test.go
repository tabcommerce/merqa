package editor

import (
	"context"
	"errors"
	"testing"

	"tabcommerce.io/api/internal/modules/themes"
)

func TestOverlayGatesMarketFiles(t *testing.T) {
	s, store, th := previewFixture(t)
	ctx := context.Background()
	session, err := s.CreatePreviewSession(ctx, store, th, "editor")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"config/markets.json":             `{"markets":{"ca":{"parent":"@default"}}}`,
		"templates/index.context.ca.json": `{"context":{"market":"ca"},"parent":"index.json","sections":{}}`,
	}
	if _, err := s.UpdateOverlay(ctx, store, session.ID, 1, files); !errors.Is(err, themes.ErrMarketOverridesUnavailable) {
		t.Fatalf("overlay without the edition: %v", err)
	}
	s.deps.MarketOverrides = true
	if seq, err := s.UpdateOverlay(ctx, store, session.ID, 2, files); err != nil || seq != 2 {
		t.Fatalf("overlay with the edition: %d %v", seq, err)
	}
}
