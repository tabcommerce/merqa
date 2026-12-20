package settings

import "testing"

func TestCheckoutPolicyHTML(t *testing.T) {
	const in = `<h2 id="x">Prices</h2><table style="width:99em"><tr><td>Free</td></tr></table><a href="/help" onclick="run()">Contact</a><script>run()</script>`
	if got := SanitizeCheckoutPolicyHTML(in); got != `<h2>Prices</h2><table><tr><td>Free</td></tr></table><a target="_blank" rel="noopener noreferrer" href="/help">Contact</a>` {
		t.Fatalf("policy: %s", got)
	}
	if got := SanitizeCheckoutHTML(in); got != `PricesFree<a href="/help">Contact</a>` {
		t.Fatalf("changed content blocks: %s", got)
	}
}

func TestCheckoutPolicyWithoutVisibleText(t *testing.T) {
	for _, in := range []string{"<p>&nbsp;<br></p>", "<h2></h2><script>not visible</script>", `<a href="/returns"></a>`, `<img src="/example.png">`} {
		if got := SanitizeCheckoutPolicyHTML(in); got != "" {
			t.Fatalf("unreadable policy %q yielded %q", in, got)
		}
	}
}
