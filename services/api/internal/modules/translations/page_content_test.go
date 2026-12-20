package translations

import (
	"errors"
	"strings"
	"testing"
)

func TestPublishedPageContentTranslation(t *testing.T) {
	c := newCSVFixture(t)
	ctx := t.Context()
	setBody := func(text string) {
		t.Helper()
		if _, err := c.db.Exec(ctx, "UPDATE commerce.content_entries SET body_html=$1 WHERE id=73", text); err != nil {
			t.Fatal(err)
		}
	}
	setBody("<p>Our policy</p>")
	get := func() Translation {
		t.Helper()
		page, err := c.s.Get(ctx, c.a.StoreID, "page", 73, "fr_FR")
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	first := get()
	if len(first.Fields) != 2 {
		t.Fatalf("page needs both title and body: %+v", first)
	}
	title, body := "Retours", "<p>Nos conditions</p><script>bad()</script>"
	saved, err := c.s.Save(ctx, c.a, "page", 73, "fr_FR", first.Version, map[string]*string{"title": &title, "content": &body})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range saved.Fields {
		if f.Value == nil || f.Outdated {
			t.Fatal(f)
		}
		if f.Field == "content" && (!f.HTML || f.Source != "<p>Our policy</p>" || !strings.Contains(*f.Value, "Nos conditions") || strings.Contains(*f.Value, "<script")) {
			t.Fatal(f)
		}
	}
	old := c.row(t, "page", "", "content")
	if old.Version != saved.Version {
		t.Fatal(old)
	}
	setBody("<p>New policy</p>")
	if _, err = c.s.Save(ctx, c.a, "page", 73, "fr_FR", saved.Version, map[string]*string{"title": nil}); !errors.Is(err, ErrFieldConflict) {
		t.Fatalf("stale editor: %v", err)
	}
	list, err := c.s.List(ctx, c.a.StoreID, "page", "fr_FR", "", 1, 10)
	if err != nil || len(list.Items) != 1 || !list.Items[0].Outdated || list.Items[0].Fields != 2 || list.Items[0].Translated != 2 {
		t.Fatalf("status: %+v %v", list, err)
	}
	old.Translation = "<p>Périmé</p>"
	c.transfer(t, "overwrite", true, "conflict", old)
	head, content := c.row(t, "page", "", "title"), c.row(t, "page", "", "content")
	head.Translation = "Nouveau"
	content.Translation = "<p>Nouvelle politique</p>"
	c.transfer(t, "overwrite", true, "applied", head, content)
	for _, f := range get().Fields {
		if f.Outdated || f.Value == nil || !strings.Contains(*f.Value, "Nouv") {
			t.Fatal(f)
		}
	}
}
