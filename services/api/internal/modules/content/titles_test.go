package content

import "testing"

// WordPress stores term names HTML-escaped ("Kiln &amp; Grain"); the admin
// shows and edits plain text, like product names.
func TestEntryTitlesArePlainText(t *testing.T) {
	e := plainTitle(ContentEntry{Title: "Kiln &amp; Grain", BlogTitle: "News &#8217;s"})
	if e.Title != "Kiln & Grain" || e.BlogTitle != "News ’s" {
		t.Fatalf("got %q / %q", e.Title, e.BlogTitle)
	}
	l := plainTitles(ContentList{Items: []ContentEntry{{Title: "A &amp; B"}}})
	if l.Items[0].Title != "A & B" {
		t.Fatalf("list title %q", l.Items[0].Title)
	}
}
