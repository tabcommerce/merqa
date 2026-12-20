package data

import "testing"

func TestPrivacyNoticeHTML(t *testing.T) {
	for _, tc := range []struct{ name, fragment, want string }{
		{"literal", "A & &lt;em&gt;B&lt;/em&gt;\r\nC", "A &amp; &lt;em&gt;B&lt;/em&gt;<br>C"},
		{"format", "<strong id=x>One <em>two</em></strong>\nthree<br>four", "<strong>One <em>two</em></strong><br>three<br>four"},
		{"paragraphs", "<p>a</p><p>b <strong>c</strong></p>", "a<br><br>b <strong>c</strong>"},
		{"nested blocks", "<div><p>a<br>b</p>\n<p><em>c</em></p></div>", "a<br>b<br><br><em>c</em>"},
		{"mixed blocks", "before<div>inside</div>after", "before<br><br>inside<br><br>after"},
		{"nested", "<p><b>x</b><strong><img src=x><em>y</em></strong></p>", "x<strong><em>y</em></strong>"},
		{"script", "<script>discard me</script><style>bad</style><a href='jav&#x61;script:void(0)'>text</a>", "text"},
		{"unsafe paths", `<a href="//example.test/a">a</a><a href="/\example.test">b</a><a href="data:,x">c</a>`, "abc"},
		{"telephone links", `<a href="tel:+49-30-1234;ext=5">Call</a> <a href="tel:112">Local</a> <a href="tel:">empty</a> <a href="tel:/123">path</a>`, `<a href="tel:+49-30-1234;ext=5">Call</a> <a href="tel:112">Local</a> empty path`},
		{"same tab", `<a href="/policy?a=1&amp;b=2" target="_blank" style="color:red">policy</a>`, `<a href="/policy?a=1&amp;b=2">policy</a>`},
		{"links", `<a href="http://a.test/p">a</a><a href="https://a.test/p">b</a><a href="mailto:a@b.test">c</a><a href="../terms">d</a>`, `<a href="http://a.test/p">a</a><a href="https://a.test/p">b</a><a href="mailto:a@b.test">c</a><a href="../terms">d</a>`},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(privacyNoticeHTML(tc.fragment)); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNoticePolicyReferences(t *testing.T) {
	policies := []Policy{{Type: "privacy", Title: "A & <script>", URL: "/pages/privacy?a=1&b=2"}, {Type: "terms", Title: "Hidden", URL: "javascript:alert(1)"}}
	got := ResolvePrivacyNotice(`<em>[privacy_policy]</em> &amp; [terms]. <a href="/[privacy_policy]">Link</a>`, policies, "Privacy", "Terms")
	want := `<em><a href="/pages/privacy?a=1&amp;b=2">A &amp; &lt;script&gt;</a></em> &amp; Terms. <a href="/[privacy_policy]">Link</a>`
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
