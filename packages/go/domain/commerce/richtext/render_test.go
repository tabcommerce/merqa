package richtext_test

import (
	"testing"

	"tabcommerce.io/domain/commerce/richtext"
)

func TestRenderableProductDescription(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{
		{"One\ntwo\n\nThree", "<p>One<br />\ntwo</p>\n<p>Three</p>\n"},
		{"One <img alt=\"first\nsecond\">\nTwo", "<p>One <img alt=\"first&#10;second\" /><br />\nTwo</p>\n"},
		{`<!-- wp:heading --><h2 class="wp-block-heading">Table</h2><!-- /wp:heading -->`, `<h2>Table</h2>`},
		{"[gallery id=7]hidden[/gallery]\n\n[unknown] visible [[gallery]]", "<p>[unknown] visible [gallery]</p>\n"},
		{"<pre><code>one\ntwo</code></pre>", "<pre><code>one\ntwo</code></pre>\n"},
		{`<!-- wp:paragraph --><p data-extra="x">Before<form>private</form><a href="https://example.org/" title="x">link</a></p>`, `<p>Before<a href="https://example.org/">link</a></p>`},
		{`<!-- wp:image --><img src="https://cdn.example.org/i" style="width: 100px; position: fixed" alt="a &amp; b">`, `<img src="https://cdn.example.org/i" style="width: 100px" alt="a &amp; b" />`},
	} {
		if got := richtext.RenderHTML(tt.raw, []string{"gallery"}); got != tt.want {
			t.Errorf("%q: got %q want %q", tt.raw, got, tt.want)
		}
	}
}
