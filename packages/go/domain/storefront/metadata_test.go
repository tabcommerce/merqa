package storefront

import (
	"strings"
	"testing"
)

func TestDescriptionSnippet(t *testing.T) {
	for source, want := range map[string]string{
		"<p> 冬季  &amp;   春季</p><p>新品</p>":                     "冬季 & 春季 新品",
		"<style>hide</style><script>hide</script><b>Sale</b>": "Sale",
		strings.Repeat("雨", 161):                              strings.Repeat("雨", 160),
		strings.Repeat("a", 159) + " b":                       strings.Repeat("a", 159),
	} {
		if got := descriptionSnippet(source); got != want {
			t.Errorf("snippet = %q, want %q", got, want)
		}
	}
}
