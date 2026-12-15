package themes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestPrimaryManifestRestoresCollectedAsset(t *testing.T) {
	s, _ := primaryService(t)
	ctx := context.Background()
	store := pgtest.Store(t, s.deps.DB)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	files, err := s.starterFiles()
	if err != nil {
		t.Fatal(err)
	}
	var path string
	var body []byte
	for p, b := range files {
		if strings.HasPrefix(p, "assets/") {
			path, body = p, b
			break
		}
	}
	sum := sha256.Sum256(body)
	file, err := s.deps.Assets.Path(hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	// Jobs GC removed the public file after it was staged, before the commit.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := s.inTx(ctx, store, func(q *sqlc.Queries) error {
		return s.writeFiles(ctx, q, store, th.ID, map[string][]byte{path: body})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("manifest committed without its public asset: %v", err)
	}
	// Without the bytes at hand, a missing asset fails the commit instead.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	err = s.inTx(ctx, store, func(q *sqlc.Queries) error {
		return s.writeManifest(ctx, q, store, th.ID, manifestOf(map[string][]byte{path: body}), nil)
	})
	if !errors.Is(err, ErrRevisionIncomplete) {
		t.Fatalf("missing asset attached: %v", err)
	}
}
