package themes

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"

	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func primaryService(t *testing.T) (*Service, *assetstore.ThemeObjects) {
	t.Helper()
	s, _ := newService(t)
	objects := assetstore.NewDirectoryThemeObjects(t.TempDir())
	s.deps.ContentObjects = objects
	return s, objects
}

func TestRepeatDocumentsReadNoObjects(t *testing.T) {
	s, objects := primaryService(t)
	ctx := context.Background()
	store := pgtest.Store(t, s.deps.DB)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Documents(ctx, store, th.ID); err != nil {
		t.Fatal(err)
	}
	before := objects.StorageReads()
	if _, docs, err := s.Documents(ctx, store, th.ID); err != nil || len(docs) == 0 {
		t.Fatalf("documents %d %v", len(docs), err)
	}
	if n := objects.StorageReads() - before; n != 0 {
		t.Fatalf("second Documents read %d objects from storage", n)
	}
}

func TestSaveOneFileReadsAtMostOneObject(t *testing.T) {
	s, objects := primaryService(t)
	ctx := context.Background()
	store := pgtest.Store(t, s.deps.DB)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	current := doc(t, s, store, th.ID, "templates/index.json")
	before := objects.StorageReads()
	if _, _, err := s.Save(ctx, store, th.ID, []Change{{Path: current.Path, Content: []byte(merchantIndex), ExpectedSHA256: current.SHA256}}); err != nil {
		t.Fatal(err)
	}
	if n := objects.StorageReads() - before; n > 1 {
		t.Fatalf("saving one file read %d objects from storage", n)
	}
}

func TestRepeatInstallStarterReadsNoObjects(t *testing.T) {
	s, objects := primaryService(t)
	ctx := context.Background()
	store := pgtest.Store(t, s.deps.DB)
	if _, err := s.InstallStarter(ctx, store, ""); err != nil {
		t.Fatal(err)
	}
	peer, other := peerService(t, s)
	before := objects.StorageReads()
	if _, err := peer.InstallStarter(ctx, other, ""); err != nil {
		t.Fatal(err)
	}
	if n := objects.StorageReads() - before; n != 0 {
		t.Fatalf("second starter install read %d objects back from storage", n)
	}
}

func TestConcurrentStagingSharesHashesWithoutDeadlock(t *testing.T) {
	s, _ := primaryService(t)
	ctx := context.Background()
	store := pgtest.Store(t, s.deps.DB)
	salt := rand.Int64()
	files := map[string][]byte{}
	for i := range 40 {
		files[fmt.Sprintf("snippets/f%d.liquid", i)] = []byte(fmt.Sprintf("shared %d %d", salt, i))
	}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- s.StageFiles(ctx, store, files)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent staging: %v", err)
		}
	}
}
