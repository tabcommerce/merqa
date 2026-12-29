package themes

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/starter"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/refs"
	"tabcommerce.io/themeproto/rendertest"
	"tabcommerce.io/themeproto/values"
)

// newerStarter is the embedded starter changed by change, as a later build.
// Each call is a distinct build, so parallel test packages never share its
// release. Call it before creating stores: its release is removed after them.
func newerStarter(t *testing.T, pool *pgxpool.Pool, version string, change func(files map[string][]byte)) Starter {
	t.Helper()
	embedded, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for p, body := range embedded {
		files[p] = body
	}
	files["snippets/price.liquid"] = append(append([]byte{}, files["snippets/price.liquid"]...), []byte("{% comment %}"+uuid.NewString()+"{% endcomment %}\n")...)
	if change != nil {
		change(files)
	}
	digest := starter.Digest(files)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM starter_releases WHERE digest = $1`, digest)
	})
	return Starter{Version: version, Files: files}
}

// serviceWith is a theme service whose starter build is st.
func serviceWith(t *testing.T, pool *pgxpool.Pool, st Starter) *Service {
	return New(Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}, Starter: st})
}

func TestThemesReportLineage(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	newer := serviceWith(t, pool, newerStarter(t, pool, "9.0.0", nil))
	store := pgtest.Store(t, pool)

	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	if th.StarterVersion != starter.Version || th.UpdateVersion != "" {
		t.Fatalf("installed theme reports %q → %q", th.StarterVersion, th.UpdateVersion)
	}
	list, err := newer.List(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if list[0].StarterVersion != starter.Version || list[0].UpdateVersion != "9.0.0" {
		t.Fatalf("with a newer starter the theme reports %q → %q", list[0].StarterVersion, list[0].UpdateVersion)
	}
	if _, err := pool.Exec(ctx, `UPDATE themes SET starter_release = NULL, starter_version = NULL WHERE id = $1`, th.ID); err != nil {
		t.Fatal(err)
	}
	legacy, _, err := newer.Get(ctx, store, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.StarterVersion != "" || legacy.UpdateVersion != "" {
		t.Fatalf("a theme without lineage reports %q → %q", legacy.StarterVersion, legacy.UpdateVersion)
	}
}

func TestMergeRules(t *testing.T) {
	// One file per case; values stand in for hashes ("" = absent).
	type row struct{ path, base, ours, theirs, want string }
	rows := []row{
		{"snippets/same.liquid", "a", "a", "a", "ours"},
		{"snippets/starter-changed.liquid", "a", "a", "b", "theirs"},
		{"snippets/merchant-changed.liquid", "a", "m", "a", "ours"},
		{"snippets/both-same.liquid", "a", "b", "b", "ours"},
		{"snippets/starter-added.liquid", "", "", "b", "theirs"},
		{"snippets/merchant-added.liquid", "", "m", "", "ours"},
		{"snippets/starter-removed.liquid", "a", "a", "", ""},
		{"snippets/merchant-removed.liquid", "a", "", "a", ""},
		{"templates/index.json", "a", "m", "b", "ours"},
		{"sections/header-group.json", "a", "m", "b", "ours"},
		{"config/settings_data.json", "a", "m", "b", "ours"},
		{"templates/page.json", "a", "", "b", ""},
	}
	split := func(rows []row) (base, ours, theirs map[string]string) {
		base, ours, theirs = map[string]string{}, map[string]string{}, map[string]string{}
		for _, r := range rows {
			for m, v := range map[*map[string]string]string{&base: r.base, &ours: r.ours, &theirs: r.theirs} {
				if v != "" {
					(*m)[r.path] = v
				}
			}
		}
		return
	}
	check := func(t *testing.T, plan mergePlan, path, want string) {
		t.Helper()
		got := ""
		switch plan.files[path] {
		case fromOurs:
			got = "ours"
		case fromTheirs:
			got = "theirs"
		}
		if got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}

	plan := merge(split(rows))
	for _, r := range rows {
		check(t, plan, r.path, r.want)
	}
	wantKept := "snippets/merchant-added.liquid snippets/merchant-changed.liquid snippets/merchant-removed.liquid"
	if got := strings.Join(plan.keptCode, " "); got != wantKept || len(plan.droppedCode) != 0 {
		t.Fatalf("kept %q dropped %v", got, plan.droppedCode)
	}

	// Both sides changed one code file: retain the proposed data and flag refusal.
	conflict := append(rows, row{"sections/hero.liquid", "a", "m", "b", ""})
	plan = merge(split(conflict))
	check(t, plan, "sections/hero.liquid", "ours")
	if strings.Join(plan.conflicts, ",") != "sections/hero.liquid" || len(plan.droppedCode) != 0 {
		t.Fatalf("conflicts %v", plan.conflicts)
	}

}

// edit saves one file of a theme the way the editor does.
func edit(t *testing.T, s *Service, store, themeID uuid.UUID, p, body string) {
	t.Helper()
	expected := ""
	_, files, err := s.Get(context.Background(), store, themeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Path == p {
			expected = f.SHA256
		}
	}
	if _, _, err := s.Save(context.Background(), store, themeID, []Change{{Path: p, Content: []byte(body), ExpectedSHA256: expected}}); err != nil {
		t.Fatalf("save %s: %v", p, err)
	}
}

func body(t *testing.T, s *Service, store, themeID uuid.UUID, p string) string {
	t.Helper()
	return string(doc(t, s, store, themeID, p).Content)
}

const (
	merchantSettings = `{"current":{"color_accent":"#123456"}}`
	merchantIndex    = `{"sections":{"hero":{"type":"hero","settings":{"heading":"Ours"}}},"order":["hero"]}`
)

func TestUpdateCarriesCustomizations(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	next := newerStarter(t, pool, "2.0.0", func(files map[string][]byte) {
		files["templates/index.json"] = []byte(`{"sections":{"hero":{"type":"hero","settings":{"heading":"Theirs"}}},"order":["hero"]}`)
		files["snippets/badge.liquid"] = []byte("<span>New</span>\n")
	})
	newer := serviceWith(t, pool, next)
	store := pgtest.Store(t, pool)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	card := body(t, s, store, live.ID, "snippets/article-card.liquid") + "{% comment %}ours{% endcomment %}\n"
	edit(t, s, store, live.ID, "config/settings_data.json", merchantSettings)
	edit(t, s, store, live.ID, "templates/index.json", merchantIndex)
	edit(t, s, store, live.ID, "snippets/article-card.liquid", card)
	before, beforeFiles, _ := s.Get(ctx, store, live.ID)

	report, err := newer.Update(ctx, store, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	u := report.Theme
	if u.Name != "Updated copy of Base" || u.Role != "unpublished" || u.StarterVersion != "2.0.0" || u.UpdateVersion != "" {
		t.Fatalf("updated theme %+v", u)
	}
	if report.FromVersion != starter.Version || report.ToVersion != "2.0.0" ||
		strings.Join(report.KeptCodeEdits, ",") != "snippets/article-card.liquid" || len(report.DroppedCodeEdits)+len(report.ResetCustomizations) != 0 {
		t.Fatalf("report %+v", report)
	}
	for p, want := range map[string]string{
		"config/settings_data.json":    merchantSettings,
		"templates/index.json":         merchantIndex,
		"snippets/article-card.liquid": card,
		"snippets/price.liquid":        string(next.Files["snippets/price.liquid"]),
		"snippets/badge.liquid":        "<span>New</span>\n",
	} {
		if got := body(t, newer, store, u.ID, p); got != want {
			t.Errorf("%s = %q, want %q", p, got, want)
		}
	}
	after, afterFiles, _ := s.Get(ctx, store, live.ID)
	if after.Role != "main" || after.Version != before.Version || len(afterFiles) != len(beforeFiles) {
		t.Fatalf("the source theme changed: %+v", after)
	}
	for i := range afterFiles {
		if afterFiles[i] != beforeFiles[i] {
			t.Fatalf("source file %s changed", afterFiles[i].Path)
		}
	}
}

func TestCustomThemeUpgradeRejectsDiscard(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	next := newerStarter(t, pool, "2.0.0", nil)
	newer := serviceWith(t, pool, next)
	store := pgtest.Store(t, pool)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	edit(t, s, store, live.ID, "config/settings_data.json", merchantSettings)
	edit(t, s, store, live.ID, "snippets/price.liquid", body(t, s, store, live.ID, "snippets/price.liquid")+"{% comment %}ours{% endcomment %}")
	before, files, err := s.Get(ctx, store, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = newer.Update(ctx, store, live.ID)
	var conflict *UpgradeConflictError
	if !errors.As(err, &conflict) || strings.Join(conflict.Paths, ",") != "snippets/price.liquid" {
		t.Fatalf("want code conflict, got %v", err)
	}
	after, afterFiles, err := s.Get(ctx, store, live.ID)
	if err != nil || before.Version != after.Version || !reflect.DeepEqual(files, afterFiles) {
		t.Fatalf("source changed: %v", err)
	}
	list, err := s.List(ctx, store)
	if err != nil || len(list) != 1 {
		t.Fatalf("rejected update created a copy: %v", err)
	}
	if body(t, s, store, live.ID, "config/settings_data.json") != merchantSettings {
		t.Fatal("configuration lost")
	}
}

func TestUpdateResetsInvalidCustomization(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	next := newerStarter(t, pool, "2.0.0", func(files map[string][]byte) {
		delete(files, "sections/logo-list.liquid")
	})
	newer := serviceWith(t, pool, next)
	store := pgtest.Store(t, pool)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	edit(t, s, store, live.ID, "templates/index.json", `{"sections":{"quotes":{"type":"logo-list"}},"order":["quotes"]}`)

	report, err := newer.Update(ctx, store, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(report.ResetCustomizations, ",") != "templates/index.json" {
		t.Fatalf("report %+v", report)
	}
	if body(t, newer, store, report.Theme.ID, "templates/index.json") != string(next.Files["templates/index.json"]) {
		t.Fatal("the invalid template was not reset to the starter's")
	}
}

func TestUpdateRefusals(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	newer := serviceWith(t, pool, newerStarter(t, pool, "2.0.0", nil))
	store := pgtest.Store(t, pool)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	count := func() int {
		list, _ := s.List(ctx, store)
		return len(list)
	}

	if _, err := s.Update(ctx, store, live.ID); !errors.Is(err, ErrUpToDate) {
		t.Fatalf("same starter: %v", err)
	}
	if _, err := newer.Update(ctx, store, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown theme: %v", err)
	}
	legacy, err := s.Copy(ctx, store, live.ID, "Legacy")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE themes SET starter_release = NULL, starter_version = NULL WHERE id = $1`, legacy.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := newer.Update(ctx, store, legacy.ID); !errors.Is(err, ErrNoLineage) {
		t.Fatalf("no lineage: %v", err)
	}
	for count() < MaxThemesPerStore {
		if _, err := s.Copy(ctx, store, live.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := newer.Update(ctx, store, live.ID); !errors.Is(err, ErrLibraryFull) {
		t.Fatalf("full library: %v", err)
	}
	if count() != MaxThemesPerStore {
		t.Fatalf("library holds %d themes", count())
	}
}

// A merchant code edit that merges cleanly but no longer validates with the
// new starter rejects the update.
func TestUpdateRejectsIncompatibleCodeEdits(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	next := newerStarter(t, pool, "2.0.0", func(files map[string][]byte) {
		files["templates/page.json"] = []byte(`{"sections":{"quotes":{"type":"logo-list"},"main":{"type":"main-page"}},"order":["quotes","main"]}`)
	})
	newer := serviceWith(t, pool, next)
	store := pgtest.Store(t, pool)
	live, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	// The merchant deletes a section no template used; the new starter uses it.
	logos := doc(t, s, store, live.ID, "sections/logo-list.liquid")
	if _, _, err := s.Save(ctx, store, live.ID, []Change{{Path: "sections/logo-list.liquid", ExpectedSHA256: logos.SHA256}}); err != nil {
		t.Fatal(err)
	}

	_, err = newer.Update(ctx, store, live.ID)
	var conflict *UpgradeConflictError
	if !errors.As(err, &conflict) || strings.Join(conflict.Paths, ",") != "sections/logo-list.liquid" {
		t.Fatalf("want incompatible code conflict, got %v", err)
	}
	list, err := s.List(ctx, store)
	if err != nil || len(list) != 1 {
		t.Fatalf("rejected update wrote a copy: %v", err)
	}
}

// A store installed from Atelier 1.x, filled by generation and customized by
// its merchant, updates to 2.0. A 1.x code edit that 2.0 also changes is never
// discarded: the update is refused naming the file, and the original theme is
// untouched. Once resolved, the copy keeps the content documents and renders.
// Settings saved under Atelier's keys (color_accent, font_body) are carried
// as saved but no longer read: there is no legacy fallback, so the accent is
// the starter's default.
func TestAtelier1ThemeUpdatesToAtelier2(t *testing.T) {
	_, pool := newService(t)
	ctx := context.Background()
	embedded, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	old := map[string][]byte{}
	for p, b := range embedded {
		old[p] = b
	}
	// The 1.x shape: settings, groups, home and hero exactly as Atelier 1.14.0 shipped them.
	if err := fs.WalkDir(os.DirFS("testdata/atelier-1x"), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		old[p], err = os.ReadFile(filepath.Join("testdata/atelier-1x", p))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	digest := starter.Digest(old)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM starter_releases WHERE digest = $1`, digest)
	})
	v1 := serviceWith(t, pool, Starter{Version: "1.14.0-shape", Files: old})
	v2 := serviceWith(t, pool, Starter{Version: starter.Version, Files: embedded})
	store := pgtest.Store(t, pool)
	live, err := v1.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	settings := `{"current":{"color_background":"#101820","color_text":"#f5f0e6","color_surface":"#1c2630","color_accent":"#c81e28","color_accent_text":"#ffffff","font_body":"Georgia, 'Times New Roman', serif"}}`
	home := `{"sections":{"hero":{"type":"hero","settings":{"heading":"Lumen & Co","text":"<p>Light for slow evenings</p>","button_label":"Shop all","button_link":"/shop/"}},
		"featured":{"type":"featured-collection","settings":{"heading":"Bestsellers","products":[{"kind":"product","id":"101"}],"products_to_show":2,"columns":2,"show_view_all":false}},
		"newsletter":{"type":"rich-text","blocks":{"heading":{"type":"heading","settings":{"heading":"Stay in the loop"}}},"block_order":["heading"]}},
		"order":["hero","featured","newsletter"]}`
	if _, err = pool.Exec(ctx, `INSERT INTO commerce.media_files(id,mime_type,url) VALUES(11,'image/png','/logo')`); err != nil {
		t.Fatal(err)
	}
	header := `{"type":"header","name":"Header","sections":{"header":{"type":"header","settings":{"logo":{"kind":"image","id":"11"},"menu":{"kind":"menu","id":"31"}}}},"order":["header"]}`
	edit(t, v1, store, live.ID, "config/settings_data.json", settings)
	edit(t, v1, store, live.ID, "templates/index.json", home)
	edit(t, v1, store, live.ID, "sections/header-group.json", header)
	edit(t, v1, store, live.ID, "sections/hero.liquid", body(t, v1, store, live.ID, "sections/hero.liquid")+"{% comment %}merchant tweak{% endcomment %}\n")
	before := body(t, v1, store, live.ID, "sections/hero.liquid")

	_, err = v2.Update(ctx, store, live.ID)
	var conflict *UpgradeConflictError
	if !errors.As(err, &conflict) || strings.Join(conflict.Paths, ",") != "sections/hero.liquid" {
		t.Fatalf("a conflicting 1.x code edit: %v", err)
	}
	if body(t, v1, store, live.ID, "sections/hero.liquid") != before {
		t.Fatal("the original theme changed")
	}
	edit(t, v1, store, live.ID, "sections/hero.liquid", string(old["sections/hero.liquid"]))

	report, err := v2.Update(ctx, store, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	u := report.Theme
	if len(report.DroppedCodeEdits)+len(report.ResetCustomizations)+len(report.KeptCodeEdits) != 0 {
		t.Fatalf("report %+v", report)
	}
	for p, want := range map[string]string{"config/settings_data.json": settings, "templates/index.json": home, "sections/header-group.json": header, "sections/hero.liquid": string(embedded["sections/hero.liquid"])} {
		if got := body(t, v2, store, u.ID, p); got != want {
			t.Errorf("%s = %.120q…", p, got)
		}
	}
	_, docs, err := v2.Documents(ctx, store, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, d := range docs {
		files[d.Path] = d.Content
	}
	out, err := client.RenderPage(client.WithExecutor(ctx, rendertest.New(t).Run), themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: files}, "index", values.Bindings{
		"shop": map[string]interface{}{"name": "Lumen & Co", "currency": "USD", "currency_decimals": 2}, "routes": map[string]interface{}{"root_url": "/", "all_products_url": "/shop/"},
		refs.ResourcesBinding: map[string]interface{}{},
	})
	html := string(out)
	if err != nil || strings.Contains(html, "Liquid error") || strings.Contains(html, "translation missing") {
		t.Fatalf("render: %v", err)
	}
	for _, want := range []string{"--merqa-accent:#111111", "Lumen &amp; Co", "Stay in the loop", `--merqa-font-body:system-ui,`} {
		if !strings.Contains(html, want) {
			t.Errorf("updated home lacks %s", want)
		}
	}
	if strings.Contains(html, "#c81e28") {
		t.Error("the Atelier color_accent still applies")
	}
}

func TestOfficialUpgradeOnlyWithinReleaseFamily(t *testing.T) {
	ctx := context.Background()
	s := catalogTestService(t)
	store := pgtest.Store(t, s.deps.DB)

	first := seedCatalogRelease(t, s, uuid.Nil, "paperlight", "1.0", "Paperlight", officialFixture("One"))
	one := catalogEntry(t, s, "paperlight")
	installed, err := s.InstallOfficial(ctx, store, one, first)
	if err != nil {
		t.Fatal(err)
	}
	other := seedCatalogRelease(t, s, uuid.Nil, "independent", "4.0", "Independent", officialFixture("Other"))
	next := seedCatalogRelease(t, s, one, "paperlight", "2.0", "Paperlight", officialFixture("Two"))
	if _, err := s.UpdateToRelease(ctx, store, installed.ID, other.ReleaseID, "en"); !errors.Is(err, ErrCatalogChanged) {
		t.Fatalf("cross-line upgrade: %v", err)
	}
	updated, err := s.UpdateToRelease(ctx, store, installed.ID, next.ReleaseID, "en")
	if err != nil || updated.Theme.Role != "unpublished" || updated.FromVersion != "1.0" || updated.ToVersion != "2.0" || updated.Theme.CatalogSource == nil || updated.Theme.CatalogSource.EntryID != one {
		t.Fatalf("updated theme: %+v %v", updated, err)
	}
	old := doc(t, s, store, installed.ID, "snippets/title.liquid")
	if string(old.Content) != "One" {
		t.Fatalf("upgrade changed enrolled source: %q", old.Content)
	}
	if _, _, err := s.Save(ctx, store, installed.ID, []Change{{Path: old.Path, Content: []byte("Merchant"), ExpectedSHA256: old.SHA256}}); err != nil {
		t.Fatal(err)
	}
	_, err = s.UpdateToRelease(ctx, store, installed.ID, next.ReleaseID, "en")
	var conflict *UpgradeConflictError
	if !errors.As(err, &conflict) || len(conflict.Paths) != 1 || conflict.Paths[0] != old.Path {
		t.Fatalf("code collision: %v", err)
	}
}

func TestCheckoutSwitchRoundTrip(t *testing.T) {
	s, pool := newService(t)
	store := pgtest.Store(t, pool)
	live, err := s.InstallStarter(t.Context(), store, "")
	if err != nil {
		t.Fatal(err)
	}
	const path = "config/settings_data.json"
	initial := body(t, s, store, live.ID, path)
	on := strings.Replace(initial, `"use_theme_checkout": false`, `"use_theme_checkout": true`, 1)
	if on == initial {
		t.Fatal("missing checkout switch")
	}
	for _, doc := range []string{on, initial} {
		edit(t, s, store, live.ID, path, doc)
		if got := body(t, s, store, live.ID, path); got != doc {
			t.Fatal("checkout choice or other theme settings lost on save")
		}
	}
	invalid := strings.Replace(on, `"use_theme_checkout": true`, `"use_theme_checkout": "true"`, 1)
	_, _, err = s.Save(t.Context(), store, live.ID, []Change{{Path: path, Content: []byte(invalid), ExpectedSHA256: doc(t, s, store, live.ID, path).SHA256}})
	var refused *InvalidError
	if !errors.As(err, &refused) || body(t, s, store, live.ID, path) != initial {
		t.Fatalf("invalid checkout selection must leave the published document alone: %v", err)
	}
}
