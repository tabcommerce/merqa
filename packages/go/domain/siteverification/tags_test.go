package siteverification

import (
	"strings"
	"testing"
)

func TestTagsAllowlistAndContent(t *testing.T) {
	for platform, name := range map[string]string{"google": "google-site-verification", "meta": "facebook-domain-verification", "microsoft": "msvalidate.01", "pinterest": "p:domain_verify"} {
		for _, input := range []struct{ hint, value string }{{platform, "Abc-123_="}, {"", " <META content='Abc-123_=' NAME=\"" + name + "\" /> "}} {
			tag, err := Parse(input.hint, input.value)
			if err != nil || tag.Name != name || tag.Content != "Abc-123_=" {
				t.Fatal(platform, input, tag, err)
			}
		}
	}
	for _, input := range []string{"", strings.Repeat("x", 257), "<script>", "onclick=alert(1)", `<meta name="other" content="a">`, `<meta name="google-site-verification" content="a" onclick="f()">`, `<meta name="google-site-verification" content="a" content="b">`, `<meta name="google-site-verification" content="a"><b>`, `<meta name="google-site-verification" content="<script>">`, `<meta name="msvalidate.01" content="a">`} {
		if _, err := Parse("google", input); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
	if _, err := Parse("", "bare"); err == nil {
		t.Fatal("bare token without a platform")
	}
}
