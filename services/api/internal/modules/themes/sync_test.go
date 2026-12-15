package themes

import (
	"context"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/starter"
	"testing"
)

func uploadManifest(t *testing.T, files map[string][]byte) []themedev.Entry {
	t.Helper()
	entries := []themedev.Entry{}
	for path, body := range files {
		entry, err := themedev.Describe(path, body)
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, entry)
	}
	return entries
}
func TestThemeSyncAtomicManifestCommit(t *testing.T) {
	s, pool := newService(t)
	s.deps.DevelopmentEnabled = true
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	main, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	history, err := s.History(ctx, store, main.ID)
	if err != nil {
		t.Fatal(err)
	}
	files, _ := starter.Files()
	for i := 0; i < 120; i++ {
		files[fmt.Sprintf("snippets/extra-%03d.liquid", i)] = []byte(fmt.Sprintf("Synthetic snippet %d", i))
	}
	files["assets/custom.css"] = []byte("body{color:#123456}")
	files["AGENTS.md"] = []byte("Only developer guidance; never a Liquid include.")
	entries := uploadManifest(t, files)
	digest, _ := themedev.Digest(entries)
	request := PrepareUpload{OperationID: uuid.New(), ThemeID: main.ID, BaseRevisionID: uuid.MustParse(history[0].ID), Digest: digest, Files: entries, Runtime: themedev.LocalRuntime()}
	prepared, err := s.PrepareUpload(ctx, store, request)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.TargetThemeID == main.ID.String() || len(prepared.Missing) != 122 {
		t.Fatalf("main was not copied or ownership reuse failed: %+v", prepared)
	}
	if _, err = s.CommitUpload(ctx, store, request.OperationID); !errors.Is(err, ErrUploadIncomplete) {
		t.Fatalf("partial commit: %v", err)
	}
	for _, entry := range prepared.Missing {
		if err = s.UploadBlob(ctx, store, request.OperationID, entry.SHA256, files[entry.Path]); err != nil {
			t.Fatal(err)
		}
	}
	result, err := s.CommitUpload(ctx, store, request.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "committed" || result.RevisionID == "" || result.Version != 2 {
		t.Fatalf("receipt: %+v", result)
	}
	manifest, err := s.RevisionManifest(ctx, store, uuid.MustParse(result.RevisionID))
	if err != nil || manifest.Revision.Digest != digest || len(manifest.Files) != len(entries) {
		t.Fatalf("not atomic: files=%d %v", len(manifest.Files), err)
	}
	current, _, err := s.Get(ctx, store, main.ID)
	if err != nil || current.Version != main.Version || current.Role != "main" {
		t.Fatalf("main changed: %+v %v", current, err)
	}
	again, err := s.CommitUpload(ctx, store, request.OperationID)
	if err != nil || again.RevisionID != result.RevisionID {
		t.Fatalf("duplicate commit: %+v %v", again, err)
	}
}

func TestThemeUploadIdentityOwnershipAndConflict(t *testing.T) {
	s, pool := newService(t)
	s.deps.DevelopmentEnabled = true
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	peer, other := peerService(t, s)
	main, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	copy, err := s.Copy(ctx, store, main.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	history, _ := s.History(ctx, store, copy.ID)
	files, _ := starter.Files()
	files["snippets/private.liquid"] = []byte("merchant private source")
	entries := uploadManifest(t, files)
	digest, _ := themedev.Digest(entries)
	req := PrepareUpload{OperationID: uuid.New(), ThemeID: copy.ID, BaseRevisionID: uuid.MustParse(history[0].ID), Digest: digest, Files: entries, Runtime: themedev.LocalRuntime()}
	first, err := s.PrepareUpload(ctx, store, req)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.PrepareUpload(ctx, store, req)
	if err != nil || again.TargetThemeID != first.TargetThemeID {
		t.Fatalf("idempotent prepare: %+v %v", again, err)
	}
	altered := req
	altered.ThemeID = main.ID
	if _, err = s.PrepareUpload(ctx, store, altered); !errors.Is(err, ErrUploadConflict) {
		t.Fatalf("identity reused: %v", err)
	}
	if _, err = peer.UploadStatus(ctx, other, req.OperationID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-store status: %v", err)
	}
	if err = peer.UploadBlob(ctx, other, req.OperationID, first.Missing[0].SHA256, files[first.Missing[0].Path]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-store blob: %v", err)
	}
	if _, _, err = s.Save(ctx, store, copy.ID, []Change{{Path: "snippets/admin.liquid", Content: []byte("Admin edit")}}); err != nil {
		t.Fatal(err)
	}
	for _, f := range first.Missing {
		if err = s.UploadBlob(ctx, store, req.OperationID, f.SHA256, files[f.Path]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.CommitUpload(ctx, store, req.OperationID); !errors.Is(err, ErrUploadConflict) {
		t.Fatalf("CAS lost: %v", err)
	}
	status, err := s.UploadStatus(ctx, store, req.OperationID)
	if err != nil || status.State != "conflict" {
		t.Fatalf("conflict receipt: %+v %v", status, err)
	}
	_, docs, err := s.Documents(ctx, store, copy.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range docs {
		if d.Path == "snippets/admin.liquid" {
			found = true
		}
	}
	if !found {
		t.Fatal("Admin edit lost")
	}
	// An arbitrary hash held by another store must never become a cache oracle.
	remote, err := peer.InstallStarter(ctx, other, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = peer.Save(ctx, other, remote.ID, []Change{{Path: "snippets/secret.liquid", Content: []byte("other tenant secret")}}); err != nil {
		t.Fatal(err)
	}
	history, _ = s.History(ctx, store, copy.ID)
	req.OperationID = uuid.New()
	req.BaseRevisionID = uuid.MustParse(history[0].ID)
	files["snippets/secret.liquid"] = []byte("other tenant secret")
	req.Files = uploadManifest(t, files)
	req.Digest, _ = themedev.Digest(req.Files)
	prepared, err := s.PrepareUpload(ctx, store, req)
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, f := range prepared.Missing {
		if f.Path == "snippets/secret.liquid" {
			found = true
		}
	}
	if !found {
		t.Fatal("other tenant hash disclosed/reused")
	}
}

func TestThemeUploadQuotaExpiryAbortAndType(t *testing.T) {
	s, pool := newService(t)
	s.deps.DevelopmentEnabled = true
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	main, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	history, _ := s.History(ctx, store, main.ID)
	files, _ := starter.Files()
	files["assets/fake.png"] = []byte("not an image")
	entries := uploadManifest(t, files)
	digest, _ := themedev.Digest(entries)
	req := PrepareUpload{OperationID: uuid.New(), ThemeID: main.ID, BaseRevisionID: uuid.MustParse(history[0].ID), Digest: digest, Files: entries, Runtime: themedev.LocalRuntime()}
	first, err := s.PrepareUpload(ctx, store, req)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.UploadBlob(ctx, store, req.OperationID, first.Missing[0].SHA256, files["assets/fake.png"]); err == nil {
		t.Fatal("fake MIME accepted")
	}
	second := req
	second.OperationID = uuid.New()
	if _, err = s.PrepareUpload(ctx, store, second); err != nil {
		t.Fatal(err)
	}
	third := req
	third.OperationID = uuid.New()
	if _, err = s.PrepareUpload(ctx, store, third); !errors.Is(err, ErrUploadQuota) {
		t.Fatalf("quota: %v", err)
	}
	if _, err = pool.Exec(ctx, "UPDATE theme_uploads SET expires_at=now()-interval '1 second' WHERE id=$1", req.OperationID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CommitUpload(ctx, store, req.OperationID); !errors.Is(err, ErrUploadClosed) {
		t.Fatalf("expired commit: %v", err)
	}
	if _, err = s.PrepareUpload(ctx, store, third); err != nil {
		t.Fatalf("expired quota not released: %v", err)
	}
	s.deps.DevelopmentEnabled = false
	if _, err = s.PrepareUpload(ctx, store, req); !errors.Is(err, ErrDevelopmentDisabled) {
		t.Fatalf("disabled: %v", err)
	}
	status, err := s.AbortUpload(ctx, store, second.OperationID)
	if err != nil || status.State != "aborted" {
		t.Fatalf("disabled abort: %+v %v", status, err)
	}
	s.deps.DevelopmentEnabled = true
	if _, err = s.CommitUpload(ctx, store, second.OperationID); !errors.Is(err, ErrUploadClosed) {
		t.Fatalf("aborted commit: %v", err)
	}
}

func TestThemeUploadPinsReusedBodiesAgainstErase(t *testing.T) {
	s, db := newService(t)
	s.deps.DevelopmentEnabled = true
	ctx := context.Background()
	store := pgtest.Store(t, db)
	peer, other := peerService(t, s)
	main, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	copy, err := s.Copy(ctx, store, main.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("only held by upload " + uuid.NewString())
	if _, _, err = s.Save(ctx, store, copy.ID, []Change{{Path: "snippets/reused.liquid", Content: body}}); err != nil {
		t.Fatal(err)
	}
	history, _ := s.History(ctx, store, main.ID)
	files, _ := starter.Files()
	files["snippets/reused.liquid"] = body
	req := PrepareUpload{OperationID: uuid.New(), ThemeID: main.ID, BaseRevisionID: uuid.MustParse(history[0].ID), Files: uploadManifest(t, files), Runtime: themedev.LocalRuntime()}
	req.Digest, _ = themedev.Digest(req.Files)
	prepared, err := s.PrepareUpload(ctx, store, req)
	if err != nil || len(prepared.Missing) != 0 {
		t.Fatalf("reuse: %+v %v", prepared, err)
	}
	if err = s.Delete(ctx, store, copy.ID); err != nil {
		t.Fatal(err)
	}
	tx, err := peer.deps.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err = peer.EraseStore(ctx, tx, other); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CommitUpload(ctx, store, req.OperationID); err != nil {
		t.Fatalf("active upload body collected: %v", err)
	}
}

func TestThemeManifestRejectsMissingAssetBeforeCommit(t *testing.T) {
	s, db := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, db)
	th, e := s.InstallStarter(ctx, store, "")
	if e != nil {
		t.Fatal(e)
	}
	err := s.inTx(ctx, store, func(q *sqlc.Queries) error {
		return s.writeFiles(ctx, q, store, th.ID, map[string][]byte{"assets/missing.css": []byte("missing from storage")})
	})
	if !errors.Is(err, ErrRevisionIncomplete) {
		t.Fatalf("attached missing asset: %v", err)
	}
}

func TestUploadReleaseAllowsNextProcessingRequest(t *testing.T) {
	s := catalogTestService(t)
	store := pgtest.Store(t, s.deps.DB)
	_, release, err := s.AdmitUpload(t.Context(), store)
	if err != nil {
		t.Fatal(err)
	}
	release()
	_, next, err := s.AdmitUpload(t.Context(), store)
	if err != nil {
		t.Fatal(err)
	}
	defer next()
	release()
	if _, _, err = s.AdmitUpload(t.Context(), store); !errors.Is(err, ErrUploadQuota) {
		t.Fatalf("stale release removed new lease: %v", err)
	}
}
