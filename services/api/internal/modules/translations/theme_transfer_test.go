package translations

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"testing"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestThemeTransferPreviewApplyRetryAndIsolation(t *testing.T) {
	testThemeTransfer(t)
}

func testThemeTransfer(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	ts := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	th, err := ts.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Themes: ts, Audit: audit.New(audit.Deps{DB: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})})
	export, err := s.ExportTheme(ctx, store, th.ID, "fr_FR")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := DecodeCSV(export.CSV)
	if err != nil {
		t.Fatal(err)
	}
	rows = rows[:1]
	rows[0].Translation = "Traduction"
	body, _ := EncodeCSV(rows)
	actor := audit.Actor{StoreID: store}
	preview, err := s.TransferTheme(ctx, actor, th.ID, "fr_FR", body, "fill_missing", false)
	if err != nil || preview.Items[0].Status != "ready" {
		t.Fatalf("preview %+v %v", preview, err)
	}
	unchanged, _ := s.ExportTheme(ctx, store, th.ID, "fr_FR")
	if unchanged.CSV != export.CSV {
		t.Fatal("preview wrote content")
	}
	applied, err := s.TransferTheme(ctx, actor, th.ID, "fr_FR", body, "fill_missing", true)
	if err != nil || applied.Items[0].Status != "applied" {
		t.Fatalf("apply %+v %v", applied, err)
	}
	again, err := s.TransferTheme(ctx, actor, th.ID, "fr_FR", body, "overwrite", true)
	if err != nil || again.Items[0].Status != "skipped" {
		t.Fatalf("retry %+v %v", again, err)
	}
	rows[0].Translation = "Different"
	stale, _ := EncodeCSV(rows)
	conflict, err := s.TransferTheme(ctx, actor, th.ID, "fr_FR", stale, "overwrite", true)
	if err != nil || conflict.Items[0].Status != "conflict" {
		t.Fatalf("stale overwrite %+v %v", conflict, err)
	}
	peerDB := pgtest.IsolatedPool(t)
	another := pgtest.Store(t, peerDB)
	peer := New(Deps{Themes: themes.New(themes.Deps{DB: peerDB}), Audit: audit.New(audit.Deps{DB: peerDB, Logger: slog.New(slog.DiscardHandler)})})
	if _, err := peer.ExportTheme(ctx, another, th.ID, "fr_FR"); err == nil {
		t.Fatal("cross-store export")
	}
	if _, err := peer.TransferTheme(ctx, audit.Actor{StoreID: another}, th.ID, "fr_FR", body, "overwrite", true); err == nil {
		t.Fatal("cross-store import")
	}
}

func TestThemeTransferReviewsOutdatedTranslation(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	ts := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	th, err := ts.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Themes: ts, Audit: audit.New(audit.Deps{DB: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})})
	actor := audit.Actor{StoreID: store}
	// Exercise a merchant-edited heading independently of Starter's default translations.
	setHeading := func(heading string) {
		t.Helper()
		_, docs, err := ts.Documents(ctx, store, th.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range docs {
			if d.Path == "templates/product.json" {
				body := fmt.Sprintf(`{"sections":{"related":{"type":"product-recommendations","blocks":{
					"header":{"type":"_section-header","static":true,"blocks":{
						"title":{"type":"heading","settings":{"heading":%q}}},"block_order":["title"]}
				}}},"order":["related"]}`, heading)
				if _, _, err := ts.Save(ctx, store, th.ID, []themes.Change{{Path: d.Path, Content: []byte(body), ExpectedSHA256: d.SHA256}}); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatal("missing product template")
	}
	setHeading("Merchant heading")
	exportRow := func() CSVRow {
		ex, e := s.ExportTheme(ctx, store, th.ID, "fr_FR")
		if e != nil {
			t.Fatal(e)
		}
		rows, e := DecodeCSV(ex.CSV)
		if e != nil {
			t.Fatal(e)
		}
		for _, r := range rows {
			if r.Source == "Merchant heading" || r.Source == "New original" {
				return r
			}
		}
		t.Fatal("missing heading")
		return CSVRow{}
	}
	transfer := func(row CSVRow, mode string, apply bool, want string) {
		t.Helper()
		body, _ := EncodeCSV([]CSVRow{row})
		out, e := s.TransferTheme(ctx, actor, th.ID, "fr_FR", body, mode, apply)
		if e != nil || len(out.Items) != 1 || out.Items[0].Status != want {
			t.Fatalf("transfer %s/%v: %+v %v", mode, apply, out, e)
		}
	}
	row := exportRow()
	row.Translation = "Traduit"
	transfer(row, "overwrite", true, "applied")
	old := exportRow()
	setHeading("New original")
	transfer(old, "overwrite", true, "conflict")
	fresh := exportRow()
	transfer(fresh, "fill_missing", true, "skipped")
	transfer(fresh, "overwrite", false, "ready")
	current, _ := ts.Content(ctx, store, th.ID, "fr_FR")
	for _, f := range current.Fields {
		if f.Source == "New original" && f.Status != "outdated" {
			t.Fatal("preview/fill_missing reviewed translation")
		}
	}
	transfer(fresh, "overwrite", true, "applied")
	transfer(fresh, "overwrite", true, "skipped")
	current, _ = ts.Content(ctx, store, th.ID, "fr_FR")
	for _, f := range current.Fields {
		if f.Source == "New original" && f.Status != "current" {
			t.Fatal("overwrite did not review translation")
		}
	}
}

func TestThemeTransferRoundTripsNestedBlockKeys(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	ts := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	th, err := ts.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	_, docs, err := ts.Documents(ctx, store, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	hashes := map[string]string{}
	for _, d := range docs {
		hashes[d.Path] = d.SHA256
	}
	root := os.DirFS("../../../../../packages/contracts/fixtures/theme/nested-blocks")
	var changes []themes.Change
	err = fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := fs.ReadFile(root, p)
		changes = append(changes, themes.Change{Path: p, Content: body, ExpectedSHA256: hashes[p]})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = ts.Save(ctx, store, th.ID, changes); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Themes: ts, Audit: audit.New(audit.Deps{DB: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})})
	exported, err := s.ExportTheme(ctx, store, th.ID, "fr_FR")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := DecodeCSV(exported.CSV)
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		rows[i].Translation = "Traduit"
	}
	body, _ := EncodeCSV(rows)
	applied, err := s.TransferTheme(ctx, audit.Actor{StoreID: store}, th.ID, "fr_FR", body, "fill_missing", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range applied.Items {
		if item.Status != "applied" {
			t.Fatalf("%+v", item)
		}
	}
	content, err := ts.Content(ctx, store, th.ID, "fr_FR")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, f := range content.Fields {
		if f.File == "templates/index.json" && f.Value != nil && *f.Value == "Traduit" {
			found[f.Block] = true
		}
	}
	if !found["one"] || !found["/heading"] {
		t.Fatalf("nested keys lost: %v", found)
	}
}
