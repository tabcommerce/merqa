package themes

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"strings"
	"sync"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestBrowserCodeSaveAtomicCopyAndReplay(t *testing.T) {
	s, pool := newService(t)
	s.deps.DevelopmentEnabled = true
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	main, e := s.InstallStarter(ctx, store, "")
	if e != nil {
		t.Fatal(e)
	}
	view, e := s.CodeContext(ctx, store, main.ID)
	if e != nil {
		t.Fatal(e)
	}
	content := ".acceptance { color: #123456; }"
	req := CodeSaveRequest{OperationID: uuid.New(), BaseRevisionID: uuid.MustParse(view.Manifest.Revision.ID), Path: "assets/acceptance.css", Content: &content}
	receipt, e := s.SaveCode(ctx, store, main.ID, req)
	if e != nil {
		t.Fatal(e)
	}
	if receipt.State != "committed" || receipt.TargetThemeID == main.ID.String() {
		t.Fatalf("unsafe receipt: %+v", receipt)
	}
	again, e := s.SaveCode(ctx, store, main.ID, req)
	if e != nil || again.RevisionID != receipt.RevisionID {
		t.Fatalf("replay: %+v %v", again, e)
	}
	text, e := s.CodeFile(ctx, store, uuid.MustParse(receipt.RevisionID), req.Path)
	if e != nil || text != content {
		t.Fatalf("file: %q %v", text, e)
	}
	current, _, e := s.Get(ctx, store, main.ID)
	if e != nil || current.Version != main.Version {
		t.Fatal("main mutated", e)
	}
	peer, other := peerService(t, s)
	if _, e = peer.CodeFile(ctx, other, uuid.MustParse(receipt.RevisionID), req.Path); !errors.Is(e, ErrNotFound) {
		t.Fatalf("foreign revision: %v", e)
	}
	changed := "changed"
	req.Content = &changed
	if _, e = s.SaveCode(ctx, store, main.ID, req); !errors.Is(e, ErrUploadConflict) {
		t.Fatalf("changed intent: %v", e)
	}
}

func TestBrowserCodeSaveRejectsStaleAndInvalid(t *testing.T) {
	s, pool := newService(t)
	s.deps.DevelopmentEnabled = true
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	main, e := s.InstallStarter(ctx, store, "")
	if e != nil {
		t.Fatal(e)
	}
	draft, e := s.Copy(ctx, store, main.ID, "")
	if e != nil {
		t.Fatal(e)
	}
	view, e := s.CodeContext(ctx, store, draft.ID)
	if e != nil {
		t.Fatal(e)
	}
	content := "acceptance"
	req := CodeSaveRequest{OperationID: uuid.New(), BaseRevisionID: uuid.MustParse(view.Manifest.Revision.ID), Path: "snippets/acceptance.liquid", Content: &content}
	if _, e = s.SaveCode(ctx, store, draft.ID, req); e != nil {
		t.Fatal(e)
	}
	req.OperationID = uuid.New()
	content = "later"
	if _, e = s.SaveCode(ctx, store, draft.ID, req); !errors.Is(e, ErrUploadConflict) {
		t.Fatalf("stale save: %v", e)
	}
	view, _ = s.CodeContext(ctx, store, draft.ID)
	req.BaseRevisionID = uuid.MustParse(view.Manifest.Revision.ID)
	for _, path := range []string{"../secret", "assets/picture.png"} {
		req.Path = path
		if _, e = s.SaveCode(ctx, store, draft.ID, req); !errors.Is(e, ErrUploadInvalid) {
			t.Fatalf("unsafe %s: %v", path, e)
		}
	}
	req.Path = "templates/index.json"
	content = "invalid json"
	req.OperationID = uuid.New()
	if _, e = s.SaveCode(ctx, store, draft.ID, req); e == nil {
		t.Fatal("invalid theme accepted")
	}
	after, _ := s.CodeContext(ctx, store, draft.ID)
	if after.Manifest.Revision.ID != view.Manifest.Revision.ID {
		t.Fatal("invalid save mutated theme")
	}
	if _, e = s.AbortUpload(ctx, store, req.OperationID); e != nil {
		t.Fatal(e)
	}
	s.deps.DevelopmentEnabled = false
	req.OperationID = uuid.New()
	req.Path = "snippets/acceptance.liquid"
	content = "valid"
	if _, e = s.SaveCode(ctx, store, draft.ID, req); !errors.Is(e, ErrDevelopmentDisabled) {
		t.Fatalf("capability bypass: %v", e)
	}
}

func codeSave(t *testing.T, s *Service, store, id uuid.UUID, path, content string) CodeSaveRequest {
	t.Helper()
	view, e := s.CodeContext(context.Background(), store, id)
	if e != nil {
		t.Fatal(e)
	}
	return CodeSaveRequest{OperationID: uuid.New(), BaseRevisionID: uuid.MustParse(view.Manifest.Revision.ID), Path: path, Content: &content}
}

func TestSaveCodeReadsNoAssets(t *testing.T) {
	s, objects := primaryService(t)
	s.deps.DevelopmentEnabled = true
	ctx := context.Background()
	store := pgtest.Store(t, s.deps.DB)
	draft, e := s.InstallStarter(ctx, store, "")
	if e != nil {
		t.Fatal(e)
	}
	if draft, e = s.Copy(ctx, store, draft.ID, "Draft"); e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.Documents(ctx, store, draft.ID); e != nil { // the editor has the documents already
		t.Fatal(e)
	}
	before := objects.StorageReads()
	receipt, e := s.SaveCode(ctx, store, draft.ID, codeSave(t, s, store, draft.ID, "snippets/acceptance.liquid", "<p>{{ 'x' }}</p>"))
	if e != nil || receipt.State != "committed" || receipt.TargetThemeID != draft.ID.String() {
		t.Fatalf("save: %+v %v", receipt, e)
	}
	if n := objects.StorageReads() - before; n != 0 {
		t.Fatalf("saving one liquid file read %d objects (theme assets) from storage", n)
	}
	text, e := s.CodeFile(ctx, store, uuid.MustParse(receipt.RevisionID), "snippets/acceptance.liquid")
	if e != nil || text != "<p>{{ 'x' }}</p>" {
		t.Fatalf("saved file: %q %v", text, e)
	}
	_, files, e := s.Get(ctx, store, draft.ID)
	assets := 0
	for _, f := range files {
		if strings.HasPrefix(f.Path, "assets/") {
			assets++
		}
	}
	if e != nil || assets < 30 {
		t.Fatalf("assets kept: %d %v", assets, e)
	}
}

func TestSaveCodeConcurrentStores(t *testing.T) {
	base, _ := newService(t)
	base.deps.DevelopmentEnabled = true
	var instances []*Service
	ctx := context.Background()
	var stores []uuid.UUID
	var drafts []uuid.UUID
	for range 3 {
		s, store := peerService(t, base)
		instances = append(instances, s)
		live, e := s.InstallStarter(ctx, store, "")
		if e != nil {
			t.Fatal(e)
		}
		draft, e := s.Copy(ctx, store, live.ID, "Draft")
		if e != nil {
			t.Fatal(e)
		}
		stores, drafts = append(stores, store), append(drafts, draft.ID)
	}
	// Take the whole-package slots so code saves must not depend on them.
	_, releaseA, e := instances[0].AdmitUpload(ctx, stores[0])
	if e != nil {
		t.Fatal(e)
	}
	defer releaseA()
	_, releaseB, e := instances[1].AdmitUpload(ctx, stores[1])
	if e != nil {
		t.Fatal(e)
	}
	defer releaseB()
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range 3 {
		s := instances[i]
		req := codeSave(t, s, stores[i], drafts[i], "snippets/concurrent.liquid", "concurrent")
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.SaveCode(ctx, stores[i], drafts[i], req)
		}()
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Errorf("store %d: %v", i, e)
		}
	}
}
