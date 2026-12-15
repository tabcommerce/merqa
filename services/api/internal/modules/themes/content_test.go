package themes

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestThemeContentTranslationsRoundTrip(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	content, err := s.Content(ctx, store, th.ID, "fr_FR")
	if err != nil {
		t.Fatal(err)
	}
	var heading *ContentField
	for i, f := range content.Fields {
		if f.File == "templates/product.json" && f.Section == "related" && f.Setting == "heading" && f.Block == "header_heading" {
			heading = &content.Fields[i]
		}
	}
	if heading == nil || heading.Source != "t:sections.defaults.product.related" || heading.Value != nil || content.Version != "" {
		t.Fatalf("heading %+v, version %q", heading, content.Version)
	}
	fr := "Vous aimerez aussi"
	saved, err := s.SaveContent(ctx, store, th.ID, "fr_FR", "", []ContentValue{{SourceDigest: heading.SourceDigest, File: heading.File, Section: heading.Section, Block: heading.Block, Setting: "heading", Value: &fr}})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range saved.Fields {
		if f.File == heading.File && f.Section == heading.Section && f.Block == heading.Block && f.Setting == "heading" && (f.Value == nil || *f.Value != fr) {
			t.Fatalf("saved heading %+v", f)
		}
	}
	if saved.Version == "" || doc(t, s, store, th.ID, "config/content.fr_FR.json").SHA256 != saved.Version {
		t.Fatalf("version %q", saved.Version)
	}
	if _, err := s.SaveContent(ctx, store, th.ID, "fr_FR", "", []ContentValue{{SourceDigest: heading.SourceDigest, File: heading.File, Section: heading.Section, Block: heading.Block, Setting: "heading", Value: &fr}}); !errors.As(err, new(*ConflictError)) {
		t.Fatalf("stale version: %v", err)
	}
	if _, err := s.SaveContent(ctx, store, th.ID, "fr_FR", saved.Version, []ContentValue{{SourceDigest: heading.SourceDigest, File: heading.File, Section: heading.Section, Setting: "max_products", Value: &fr}}); !errors.As(err, new(*InvalidError)) {
		t.Fatalf("a non-text setting was accepted: %v", err)
	}
	cleared, err := s.SaveContent(ctx, store, th.ID, "fr_FR", saved.Version, []ContentValue{{SourceDigest: heading.SourceDigest, File: heading.File, Section: heading.Section, Block: heading.Block, Setting: "heading", Value: nil}})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range cleared.Fields {
		if f.Value != nil {
			t.Fatalf("cleared but still %+v", f)
		}
	}
}

func TestContentSourceConflict(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	content, err := s.Content(ctx, store, th.ID, "fr_FR")
	if err != nil {
		t.Fatal(err)
	}
	var heading ContentField
	for _, f := range content.Fields {
		if f.File == "templates/product.json" && f.Section == "related" && f.Setting == "heading" && f.Block == "header_heading" {
			heading = f
		}
	}
	text := "Traduit"
	values := []ContentValue{{SourceDigest: heading.SourceDigest, File: heading.File, Section: heading.Section, Block: heading.Block, Setting: heading.Setting, Value: &text}}
	d := doc(t, s, store, th.ID, heading.File)
	changed := bytes.ReplaceAll(d.Content, []byte("t:sections.defaults.product.related"), []byte("Changed original"))
	if _, _, err := s.Save(ctx, store, th.ID, []Change{{Path: d.Path, Content: changed, ExpectedSHA256: d.SHA256}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveContent(ctx, store, th.ID, "fr_FR", content.Version, values); !errors.As(err, new(*ConflictError)) {
		t.Fatalf("stale original accepted: %v", err)
	}
	fresh, _ := s.Content(ctx, store, th.ID, "fr_FR")
	for _, f := range fresh.Fields {
		if f.File == heading.File && f.Section == heading.Section && f.Block == heading.Block && f.Setting == heading.Setting {
			values[0].SourceDigest = hexSum(sumOf([]byte(f.Source)))
		}
	}
	if _, err := s.SaveContent(ctx, store, th.ID, "fr_FR", fresh.Version, values); err != nil {
		t.Fatalf("fresh source: %v", err)
	}
}

func reviewField(t *testing.T, content ThemeContent) ContentField {
	t.Helper()
	for _, f := range content.Fields {
		if f.File == "templates/product.json" && f.Section == "related" && f.Setting == "heading" && f.Block == "header_heading" {
			return f
		}
	}
	t.Fatal("missing product heading")
	return ContentField{}
}
func reviewValue(f ContentField, value *string) ContentValue {
	return ContentValue{File: f.File, Section: f.Section, Block: f.Block, Setting: f.Setting, Value: value, SourceDigest: f.SourceDigest}
}
func changeReviewSource(t *testing.T, s *Service, store, id uuid.UUID, from, to string) {
	t.Helper()
	d := doc(t, s, store, id, "templates/product.json")
	changed := bytes.ReplaceAll(d.Content, []byte(from), []byte(to))
	if bytes.Equal(changed, d.Content) {
		t.Fatal("fixture source not found")
	}
	if _, _, err := s.Save(context.Background(), store, id, []Change{{Path: d.Path, Content: changed, ExpectedSHA256: d.SHA256}}); err != nil {
		t.Fatal(err)
	}
}
func TestThemeTranslationReviewLifecycle(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	read := func() ThemeContent {
		c, e := s.Content(ctx, store, th.ID, "fr_FR")
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	c := read()
	f := reviewField(t, c)
	if f.Status != "missing" || len(f.SourceDigest) != 64 {
		t.Fatalf("missing: %+v", f)
	}
	// Existing files acquire no invented baseline on read or unrelated save.
	legacy := []byte(`{"templates/product.json":{"` + f.Section + `":{"blocks":{"` + f.Block + `":{"heading":"Traduit"}}}}}`)
	if _, _, err := s.Save(ctx, store, th.ID, []Change{{Path: "config/content.fr_FR.json", Content: legacy}}); err != nil {
		t.Fatal(err)
	}
	c = read()
	f = reviewField(t, c)
	if f.Status != "unverified" {
		t.Fatalf("legacy: %+v", f)
	}
	clearedLegacy, clearErr := s.SaveContent(ctx, store, th.ID, "fr_FR", c.Version, []ContentValue{reviewValue(f, nil)})
	if clearErr != nil || reviewField(t, clearedLegacy).Status != "missing" {
		t.Fatalf("clear legacy: %v", clearErr)
	}
	if _, _, err := s.Save(ctx, store, th.ID, []Change{{Path: "config/content.fr_FR.json", Content: legacy}}); err != nil {
		t.Fatal(err)
	}
	c = read()
	f = reviewField(t, c)
	originalVersion := c.Version
	var other ContentField
	for _, candidate := range c.Fields {
		if candidate.File != f.File {
			other = candidate
			break
		}
	}
	if other.File == "" {
		t.Fatal("missing other fixture")
	}
	translated := "Autre"
	c, err = s.SaveContent(ctx, store, th.ID, "fr_FR", c.Version, []ContentValue{reviewValue(other, &translated)})
	if err != nil {
		t.Fatal(err)
	}
	if reviewField(t, c).Status != "unverified" {
		t.Fatal("unrelated save reviewed legacy")
	}
	f = reviewField(t, c)
	c, err = s.SaveContent(ctx, store, th.ID, "fr_FR", c.Version, []ContentValue{reviewValue(f, f.Value)})
	if err != nil {
		t.Fatal(err)
	}
	if c.Version == originalVersion || reviewField(t, c).Status != "current" {
		t.Fatal("same-value review not persisted")
	}

	// Copy, starter update and export must carry the accepted source metadata.
	baseline := doc(t, s, store, th.ID, "config/content.fr_FR.json").Content
	copied, e := s.Copy(ctx, store, th.ID, "")
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(baseline, doc(t, s, store, copied.ID, "config/content.fr_FR.json").Content) {
		t.Fatal("copy lost metadata")
	}
	next := newerStarter(t, pool, "2.0.0", func(files map[string][]byte) { files["snippets/badge.liquid"] = []byte("<span>New</span>") })
	newer := serviceWith(t, pool, next)
	updated, e := newer.Update(ctx, store, th.ID)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(baseline, doc(t, newer, store, updated.Theme.ID, "config/content.fr_FR.json").Content) {
		t.Fatal("starter update lost metadata")
	}
	exported, e := s.Export(ctx, store)
	if e != nil {
		t.Fatal(e)
	}
	archive, e := zip.NewReader(bytes.NewReader(exported), int64(len(exported)))
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, entry := range archive.File {
		if entry.Name == th.ID.String()+"/config/content.fr_FR.json" {
			reader, e := entry.Open()
			if e != nil {
				t.Fatal(e)
			}
			body, e := io.ReadAll(reader)
			reader.Close()
			if e != nil || !bytes.Equal(body, baseline) {
				t.Fatal("export lost metadata")
			}
			found = true
		}
	}
	if !found {
		t.Fatal("translation missing from export")
	}
	changeReviewSource(t, s, store, th.ID, "t:sections.defaults.product.related", "Changed original")
	c = read()
	f = reviewField(t, c)
	if f.Status != "outdated" || f.Value == nil || *f.Value != "Traduit" {
		t.Fatalf("changed: %+v", f)
	}
	translated = "Autre encore"
	c, err = s.SaveContent(ctx, store, th.ID, "fr_FR", c.Version, []ContentValue{reviewValue(other, &translated)})
	if err != nil || reviewField(t, c).Status != "outdated" {
		t.Fatalf("unrelated save reviewed outdated: %v", err)
	}
	// Reverting the source makes the accepted baseline current again.
	changeReviewSource(t, s, store, th.ID, "Changed original", "t:sections.defaults.product.related")
	if reviewField(t, read()).Status != "current" {
		t.Fatal("source revert not recognized")
	}
	changeReviewSource(t, s, store, th.ID, "t:sections.defaults.product.related", "Changed original")
	c = read()
	f = reviewField(t, c)
	c, err = s.SaveContent(ctx, store, th.ID, "fr_FR", c.Version, []ContentValue{reviewValue(f, f.Value)})
	if err != nil || reviewField(t, c).Status != "current" {
		t.Fatalf("confirm: %v", err)
	}
	c, err = s.SaveContent(ctx, store, th.ID, "fr_FR", c.Version, []ContentValue{reviewValue(reviewField(t, c), nil)})
	if err != nil || reviewField(t, c).Status != "missing" {
		t.Fatalf("clear: %v", err)
	}
	var stored map[string]any
	if err := json.Unmarshal(doc(t, s, store, th.ID, "config/content.fr_FR.json").Content, &stored); err != nil {
		t.Fatal(err)
	}
	if _, ok := stored[f.File]; ok {
		t.Fatal("clear left section or its metadata")
	}
}
func TestThemeTranslationRequiresReadSource(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Content(ctx, store, th.ID, "fr_FR")
	if err != nil {
		t.Fatal(err)
	}
	f := reviewField(t, c)
	value := "Traduit"
	v := reviewValue(f, &value)
	for _, digest := range []string{"", "bad", strings.Repeat("A", 64)} {
		invalid := v
		invalid.SourceDigest = digest
		if _, err := s.SaveContent(ctx, store, th.ID, "fr_FR", c.Version, []ContentValue{invalid}); !errors.As(err, new(*InvalidError)) {
			t.Fatalf("invalid digest accepted: %v", err)
		}
	}
	if _, err := s.SaveContent(ctx, store, th.ID, "fr_FR", c.Version, []ContentValue{v, v}); !errors.As(err, new(*InvalidError)) {
		t.Fatalf("duplicate accepted: %v", err)
	}
	changeReviewSource(t, s, store, th.ID, f.Source, "New source")
	for _, value := range []*string{&value, nil} {
		v.Value = value
		if _, err := s.SaveContent(ctx, store, th.ID, "fr_FR", c.Version, []ContentValue{v}); !errors.As(err, new(*ConflictError)) {
			t.Fatalf("stale source save/clear: %v", err)
		}
	}
	fresh, _ := s.Content(ctx, store, th.ID, "fr_FR")
	if fresh.Version != "" {
		t.Fatal("failed saves mutated translations")
	}
	// A setting removed after it was read conflicts inside the locked snapshot guard.
	if err := contentSourceGuard(ctx, []ContentValue{v})(memTheme{docs: map[string][]byte{}, assets: map[string]bool{}}); !errors.As(err, new(*ConflictError)) {
		t.Fatalf("removed source guard: %v", err)
	}
}

func TestContentStatusCoversNestedBlocks(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	_, docs, err := s.Documents(ctx, store, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	hashes := map[string]string{}
	for _, d := range docs {
		hashes[d.Path] = d.SHA256
	}
	root := os.DirFS("../../../../../packages/contracts/fixtures/theme/nested-blocks")
	var changes []Change
	err = fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := fs.ReadFile(root, p)
		changes = append(changes, Change{Path: p, Content: body, ExpectedSHA256: hashes[p]})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.Save(ctx, store, th.ID, changes); err != nil {
		t.Fatal(err)
	}
	content, err := s.Content(ctx, store, th.ID, "fr_FR")
	if err != nil {
		t.Fatal(err)
	}
	var values []ContentValue
	for _, f := range content.Fields {
		if f.File == "templates/index.json" && (f.Block == "one" || f.Block == "/heading") {
			value := "Traduction " + f.Block
			values = append(values, ContentValue{File: f.File, Section: f.Section, Block: f.Block, Setting: f.Setting, SourceDigest: f.SourceDigest, Value: &value})
		}
	}
	if len(values) != 2 {
		t.Fatalf("nested fields missing: %+v", content.Fields)
	}
	saved, err := s.SaveContent(ctx, store, th.ID, "fr_FR", content.Version, values)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range values {
		found := false
		for _, f := range saved.Fields {
			if f.Block == v.Block && f.File == v.File {
				found = f.Value != nil && *f.Value == *v.Value
			}
		}
		if !found {
			t.Fatalf("key lost: %s", v.Block)
		}
	}
	values[0].SourceDigest = strings.Repeat("0", 64)
	if _, err = s.SaveContent(ctx, store, th.ID, "fr_FR", saved.Version, values); err == nil {
		t.Fatal("stale nested source accepted")
	}
}

func TestReadinessTranslationStatus(t *testing.T) {
	s, pool := newService(t)
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	states, err := s.TranslationReadiness(ctx, store, th.ID, []string{"fr_FR", "de_DE"})
	if err != nil || states["fr_FR"] != "warning" || states["de_DE"] != "warning" {
		t.Fatalf("missing translations: %v %v", states, err)
	}
	content, err := s.Content(ctx, store, th.ID, "fr_FR")
	if err != nil {
		t.Fatal(err)
	}
	values := []ContentValue{}
	for _, field := range content.Fields {
		if strings.TrimSpace(field.Source) != "" {
			text := "Traduction"
			values = append(values, reviewValue(field, &text))
		}
	}
	if _, err = s.SaveContent(ctx, store, th.ID, "fr_FR", content.Version, values); err != nil {
		t.Fatal(err)
	}
	states, err = s.TranslationReadiness(ctx, store, th.ID, []string{"fr_FR", "de_DE"})
	if err != nil || states["fr_FR"] != "ok" || states["de_DE"] != "warning" {
		t.Fatalf("after translating all nonempty source text: %v %v", states, err)
	}
	peer, other := peerService(t, s)
	if _, err = peer.TranslationReadiness(ctx, other, th.ID, []string{"fr_FR"}); err == nil {
		t.Fatal("read another store's theme")
	}
}
